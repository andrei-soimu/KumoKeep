package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// Device login follows OAuth 2.0 for native apps (RFC 8252): the client opens
// the browser on /devices/authorize with a PKCE challenge (RFC 7636) and a
// loopback redirect URI; the signed-in user approves; the browser is sent to
// the loopback address with a one-time code, which the client exchanges for
// tokens. The KumoKeep password is never typed into the client.

const (
	AccessTokenTTL  = 15 * time.Minute
	RefreshTokenTTL = 30 * 24 * time.Hour
	AuthCodeTTL     = 2 * time.Minute

	// Token prefixes make leaked tokens recognisable to secret scanners.
	accessPrefix  = "kka_"
	refreshPrefix = "kkr_"

	MaxDeviceNameRunes = 64
	maxStateBytes      = 512
)

// Scopes a device can be granted. Browser sessions have all of them.
const (
	ScopeFiles       = "files"        // files, notes and photos: browse, sync, upload
	ScopeVaultBackup = "vault.backup" // download the encrypted vault for backups
)

var knownScopes = []string{ScopeFiles, ScopeVaultBackup}

var deviceKinds = []string{"desktop", "mobile", "cli"}

var (
	ErrInvalidRedirectURI = &FieldError{Code: "invalid_redirect_uri", Field: "redirect_uri",
		Msg: "redirect_uri must be a loopback address with a port, e.g. http://127.0.0.1:53682/callback"}
	ErrInvalidScope = &FieldError{Code: "invalid_scope", Field: "scope",
		Msg: `scopes must include "files" and may include "vault.backup"`}
	ErrInvalidCodeChallenge = &FieldError{Code: "invalid_code_challenge", Field: "code_challenge",
		Msg: "a PKCE S256 code_challenge is required"}
	ErrInvalidDeviceName = &FieldError{Code: "invalid_device_name", Field: "device_name",
		Params: map[string]any{"max": MaxDeviceNameRunes}, Msg: "device name must be 1-64 characters"}
	ErrInvalidDeviceKind = &FieldError{Code: "invalid_device_kind", Field: "device_kind",
		Msg: `device_kind must be "desktop", "mobile" or "cli"`}
	ErrInvalidState = &FieldError{Code: "bad_request", Field: "state", Msg: "state is too long"}

	ErrInvalidGrant      = apperr.New("invalid_grant", "the code or refresh token is invalid, expired or already used")
	ErrInsufficientScope = apperr.New("insufficient_scope", "this device isn't allowed to do that")
)

// AuthorizeRequest is what a device asks for on the approval page.
type AuthorizeRequest struct {
	DeviceName          string
	DeviceKind          string
	Scopes              []string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	State               string
}

// Tokens are issued to a device on approval and on every refresh.
type Tokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresIn    int // access token lifetime, seconds
}

// ValidateRedirectURI accepts only loopback HTTP URIs with an explicit port
// (RFC 8252 §7.3). The code can then only reach a program on the user's own
// machine, so a link crafted by someone else can't deliver it to them.
// "localhost" is refused: it can be resolved to a non-loopback address.
func ValidateRedirectURI(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Opaque != "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return nil, ErrInvalidRedirectURI
	}
	if h := u.Hostname(); h != "127.0.0.1" && h != "::1" {
		return nil, ErrInvalidRedirectURI
	}
	if u.Port() == "" {
		return nil, ErrInvalidRedirectURI
	}
	return u, nil
}

// NormalizeScopes validates scopes and returns them in canonical order.
func NormalizeScopes(scopes []string) ([]string, error) {
	var out []string
	for _, k := range knownScopes {
		if slices.Contains(scopes, k) {
			out = append(out, k)
		}
	}
	for _, sc := range scopes {
		if !slices.Contains(knownScopes, sc) {
			return nil, ErrInvalidScope
		}
	}
	if !slices.Contains(out, ScopeFiles) {
		return nil, ErrInvalidScope
	}
	return out, nil
}

func normalizeDeviceName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if !utf8.ValidString(name) || n == 0 || n > MaxDeviceNameRunes {
		return "", ErrInvalidDeviceName
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidDeviceName
	}
	return name, nil
}

func validChallenge(method, challenge string) bool {
	if method != "S256" {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(challenge)
	return err == nil && len(b) == sha256.Size
}

// validVerifier checks RFC 7636 §4.1: 43-128 unreserved characters.
func validVerifier(v string) bool {
	if len(v) < 43 || len(v) > 128 {
		return false
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)) {
			return false
		}
	}
	return true
}

// ValidateAuthorizeRequest checks a request before it is shown or approved.
// It returns the normalised device name and scopes.
func ValidateAuthorizeRequest(req AuthorizeRequest) (name string, scopes []string, err error) {
	if _, err := ValidateRedirectURI(req.RedirectURI); err != nil {
		return "", nil, err
	}
	if len(req.State) > maxStateBytes {
		return "", nil, ErrInvalidState
	}
	if !validChallenge(req.CodeChallengeMethod, req.CodeChallenge) {
		return "", nil, ErrInvalidCodeChallenge
	}
	if !slices.Contains(deviceKinds, req.DeviceKind) {
		return "", nil, ErrInvalidDeviceKind
	}
	if name, err = normalizeDeviceName(req.DeviceName); err != nil {
		return "", nil, err
	}
	scopes, err = NormalizeScopes(req.Scopes)
	return name, scopes, err
}

// RedirectWith returns redirectURI with params added to its query, keeping
// any query it already has.
func RedirectWith(redirectURI string, params url.Values) string {
	u, _ := url.Parse(redirectURI)
	q := u.Query()
	for k, vs := range params {
		for _, v := range vs {
			if v != "" {
				q.Add(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Authorize records the signed-in user's approval and returns a one-time code.
func (s *Service) Authorize(ctx context.Context, user store.User, req AuthorizeRequest, meta ClientMeta) (string, error) {
	name, scopes, err := ValidateAuthorizeRequest(req)
	if err != nil {
		return "", err
	}
	code, hash, err := NewToken()
	if err != nil {
		return "", err
	}
	now := s.now()
	if err := s.q.CreateAuthCode(ctx, store.CreateAuthCodeParams{
		CodeHash: hash, UserID: user.ID, DeviceName: name, DeviceKind: req.DeviceKind,
		Scopes: strings.Join(scopes, " "), RedirectURI: req.RedirectURI, CodeChallenge: req.CodeChallenge,
		CreatedAt: now.Unix(), ExpiresAt: now.Add(AuthCodeTTL).Unix(),
	}); err != nil {
		return "", err
	}
	s.Audit(ctx, user.ID, "device.approved", meta, map[string]any{"name": name, "kind": req.DeviceKind, "scopes": scopes})
	return code, nil
}

// ExchangeCode turns an approved code into a device and its first tokens.
// The code is consumed before the PKCE check, so it can't be retried with
// guessed verifiers.
func (s *Service) ExchangeCode(ctx context.Context, code, verifier, redirectURI string, meta ClientMeta) (Tokens, store.Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	now := s.now()

	ac, err := q.UseAuthCode(ctx, store.UseAuthCodeParams{Now: sql.NullInt64{Int64: now.Unix(), Valid: true}, CodeHash: HashToken(code)})
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	if !validVerifier(verifier) || ac.RedirectURI != redirectURI ||
		subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(ac.CodeChallenge)) != 1 {
		if err := tx.Commit(); err != nil { // keep the code consumed
			return Tokens{}, store.Device{}, err
		}
		s.Audit(ctx, ac.UserID, "device.code_rejected", meta, nil)
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}

	t, d, err := s.addDevice(ctx, q, ac.UserID, ac.DeviceName, ac.DeviceKind, ac.Scopes, meta)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, store.Device{}, err
	}
	s.Audit(ctx, ac.UserID, "device.added", meta, map[string]any{"device": d.ID, "name": d.Name})
	return t, d, nil
}

// addDevice creates a device and its first tokens; the caller commits q's
// transaction and audits device.added.
func (s *Service) addDevice(ctx context.Context, q *store.Queries, userID, name, kind, scopes string, meta ClientMeta) (Tokens, store.Device, error) {
	now := s.now()
	d, err := q.CreateDevice(ctx, store.CreateDeviceParams{
		ID: uuid.NewString(), UserID: userID, Name: name, Kind: kind, Scopes: scopes,
		CreatedAt: now.Unix(), LastSeenAt: now.Unix(), LastIP: meta.IP,
	})
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	t, err := s.issueTokens(ctx, q, d.ID)
	return t, d, err
}

func (s *Service) issueTokens(ctx context.Context, q *store.Queries, deviceID string) (Tokens, error) {
	now := s.now()
	newTok := func(prefix, kind string, ttl time.Duration) (string, error) {
		raw, _, err := NewToken()
		if err != nil {
			return "", err
		}
		tok := prefix + raw
		return tok, q.CreateDeviceToken(ctx, store.CreateDeviceTokenParams{
			TokenHash: HashToken(tok), DeviceID: deviceID, Kind: kind, CreatedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix(),
		})
	}
	access, err := newTok(accessPrefix, "access", AccessTokenTTL)
	if err != nil {
		return Tokens{}, err
	}
	refresh, err := newTok(refreshPrefix, "refresh", RefreshTokenTTL)
	if err != nil {
		return Tokens{}, err
	}
	return Tokens{AccessToken: access, RefreshToken: refresh, ExpiresIn: int(AccessTokenTTL / time.Second)}, nil
}

// Refresh rotates a refresh token: the old one stops working and a new pair
// is issued. Presenting an already-used refresh token means it was copied, so
// the whole device is revoked (RFC 6819 §5.2.2.3).
func (s *Service) Refresh(ctx context.Context, refreshToken string, meta ClientMeta) (Tokens, store.Device, error) {
	if !strings.HasPrefix(refreshToken, refreshPrefix) {
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	now := s.now()
	hash := HashToken(refreshToken)

	row, err := q.GetRefreshToken(ctx, hash)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	d := row.Device
	if d.RevokedAt.Valid || row.ExpiresAt <= now.Unix() {
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	if u, err := q.GetUserByID(ctx, d.UserID); err != nil || u.DisabledAt.Valid {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Tokens{}, store.Device{}, err
		}
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	if row.UsedAt.Valid {
		if err := s.revokeDevice(ctx, q, d.UserID, d.ID); err != nil {
			return Tokens{}, store.Device{}, err
		}
		if err := tx.Commit(); err != nil {
			return Tokens{}, store.Device{}, err
		}
		s.Audit(ctx, d.UserID, "device.refresh_reuse_revoked", meta, map[string]any{"device": d.ID, "name": d.Name})
		return Tokens{}, store.Device{}, ErrInvalidGrant
	}
	if n, err := q.MarkRefreshTokenUsed(ctx, store.MarkRefreshTokenUsedParams{
		UsedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, TokenHash: hash,
	}); err != nil || n != 1 {
		if err == nil {
			err = ErrInvalidGrant
		}
		return Tokens{}, store.Device{}, err
	}
	t, err := s.issueTokens(ctx, q, d.ID)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	if err := q.TouchDevice(ctx, store.TouchDeviceParams{LastSeenAt: now.Unix(), LastIP: meta.IP, ID: d.ID}); err != nil {
		return Tokens{}, store.Device{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, store.Device{}, err
	}
	return t, d, nil
}

// AuthenticateDevice resolves a bearer access token to its user and device.
func (s *Service) AuthenticateDevice(ctx context.Context, token, ip string) (store.User, store.Device, error) {
	if !strings.HasPrefix(token, accessPrefix) {
		return store.User{}, store.Device{}, ErrUnauthenticated
	}
	now := s.now()
	row, err := s.q.GetAccessToken(ctx, store.GetAccessTokenParams{TokenHash: HashToken(token), ExpiresAt: now.Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return store.User{}, store.Device{}, ErrUnauthenticated
	}
	if err != nil {
		return store.User{}, store.Device{}, err
	}
	if row.User.DisabledAt.Valid {
		return store.User{}, store.Device{}, ErrUnauthenticated
	}
	if now.Unix()-row.Device.LastSeenAt >= int64(touchInterval/time.Second) {
		if err := s.q.TouchDevice(ctx, store.TouchDeviceParams{LastSeenAt: now.Unix(), LastIP: ip, ID: row.Device.ID}); err != nil {
			s.log.Warn("touch device failed", "err", err)
		}
	}
	return row.User, row.Device, nil
}

// HasScope reports whether a device was granted scope.
func HasScope(d store.Device, scope string) bool {
	return slices.Contains(strings.Fields(d.Scopes), scope)
}

// ListDevices returns the user's active devices, most recently seen first.
func (s *Service) ListDevices(ctx context.Context, userID string) ([]store.Device, error) {
	return s.q.ListDevices(ctx, userID)
}

// RevokeDevice signs a device out: its tokens stop working immediately.
func (s *Service) RevokeDevice(ctx context.Context, userID, deviceID string, meta ClientMeta) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.revokeDevice(ctx, s.q.WithTx(tx), userID, deviceID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Audit(ctx, userID, "device.revoked", meta, map[string]any{"device": deviceID})
	return nil
}

var ErrDeviceNotFound = apperr.New("not_found", "no such device")

func (s *Service) revokeDevice(ctx context.Context, q *store.Queries, userID, deviceID string) error {
	n, err := q.RevokeDevice(ctx, store.RevokeDeviceParams{
		RevokedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: deviceID, UserID: userID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrDeviceNotFound
	}
	return q.DeleteDeviceTokens(ctx, deviceID)
}

// CleanupExpiredDeviceTokens removes expired tokens and authorization codes.
func (s *Service) CleanupExpiredDeviceTokens(ctx context.Context) (int64, error) {
	now := s.now().Unix()
	n, err := s.q.DeleteExpiredDeviceTokens(ctx, now)
	if err != nil {
		return n, err
	}
	c, err := s.q.DeleteExpiredAuthCodes(ctx, now)
	return n + c, err
}
