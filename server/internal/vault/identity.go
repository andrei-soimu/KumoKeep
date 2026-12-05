package vault

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

const (
	kdfPBKDF2   = 0
	kdfArgon2id = 1
	// Defaults told to unknown emails, so prelogin doesn't reveal accounts.
	defaultPBKDF2Iterations = 600_000
)

type account struct {
	UserID         string
	Email          string
	Name           string
	PasswordHash   string
	Hint           string
	Kdf            int
	KdfIterations  int
	KdfMemory      sql.NullInt64
	KdfParallelism sql.NullInt64
	UserKey        string
	KeyID          sql.NullString
	PublicKey      string
	PrivateKey     string
	SecurityStamp  string
	RevisionMs     int64
	CreatedAt      int64
	TwoFactor      bool // two-step login is on
}

const accountColumns = `user_id, email, name, password_hash, password_hint, kdf, kdf_iterations, kdf_memory, kdf_parallelism,
	user_key, key_id, public_key, private_key, security_stamp, revision_ms, created_at,
	EXISTS (SELECT 1 FROM vault_two_factor t WHERE t.user_id = vault_accounts.user_id)`

func scanAccount(row interface{ Scan(...any) error }) (*account, error) {
	var a account
	err := row.Scan(&a.UserID, &a.Email, &a.Name, &a.PasswordHash, &a.Hint, &a.Kdf, &a.KdfIterations, &a.KdfMemory,
		&a.KdfParallelism, &a.UserKey, &a.KeyID, &a.PublicKey, &a.PrivateKey, &a.SecurityStamp, &a.RevisionMs, &a.CreatedAt, &a.TwoFactor)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Service) accountByUser(ctx context.Context, userID string) (*account, error) {
	return scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM vault_accounts WHERE user_id = ?`, userID))
}

func (s *Service) accountByEmail(ctx context.Context, email string) (*account, error) {
	return scanAccount(s.db.QueryRowContext(ctx, `SELECT `+accountColumns+` FROM vault_accounts WHERE email = ?`, normEmail(email)))
}

func normEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func newID() string { return uuid.NewString() }

func newStamp() string {
	b := make([]byte, 16)
	rand.Read(b)
	return uuid.Must(uuid.FromBytes(b)).String()
}

// touch records that something in the vault changed: clients compare the
// revision date to decide whether to sync.
func (s *Service) touch(ctx context.Context, q interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, userID string) error {
	_, err := q.ExecContext(ctx, `UPDATE vault_accounts SET revision_ms = ? WHERE user_id = ?`, s.now().UnixMilli(), userID)
	return err
}

func kdfJSON(kdf, iter int, mem, par sql.NullInt64) map[string]any {
	m := map[string]any{"kdf": kdf, "kdfIterations": iter, "kdfMemory": nil, "kdfParallelism": nil}
	if mem.Valid {
		m["kdfMemory"] = mem.Int64
	}
	if par.Valid {
		m["kdfParallelism"] = par.Int64
	}
	m["kdfSettings"] = map[string]any{"kdfType": kdf, "iterations": iter, "memory": m["kdfMemory"], "parallelism": m["kdfParallelism"]}
	m["salt"] = nil
	return m
}

// handlePrelogin tells an app how to derive keys for an email. Unknown
// emails get the defaults, like real ones, so accounts can't be probed.
func (s *Service) handlePrelogin(w http.ResponseWriter, r *http.Request) {
	if !s.unauthByIP.allow(s.ClientIP(r)) {
		s.fail(w, r, errRateLimited)
		return
	}
	var req struct {
		Email string `json:"email"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	a, err := s.accountByEmail(r.Context(), req.Email)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeJSON(w, http.StatusOK, kdfJSON(kdfPBKDF2, defaultPBKDF2Iterations, sql.NullInt64{}, sql.NullInt64{}))
	case err != nil:
		s.fail(w, r, err)
	default:
		writeJSON(w, http.StatusOK, kdfJSON(a.Kdf, a.KdfIterations, a.KdfMemory, a.KdfParallelism))
	}
}

var errRegistrationClosed = badRequest(
	"Creating a vault account isn't allowed for this email right now. Allow it in KumoKeep (Passwords page), then try again within an hour.")

// registrationUser returns the KumoKeep user who may create a vault account
// with this email now.
func (s *Service) registrationUser(ctx context.Context, email string) (userID, username string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT u.id, u.username FROM users u JOIN vault_registrations r ON r.user_id = u.id
		WHERE u.email = ? COLLATE NOCASE AND r.expires_at > ? AND u.disabled_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM vault_accounts a WHERE a.user_id = u.id)`,
		normEmail(email), s.now().UnixMilli()).Scan(&userID, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errRegistrationClosed
	}
	return userID, username, err
}

// registerToken binds the start of a registration (email and name) to its
// finish, like the email verification link would.
func (s *Service) registerToken(email, name string, exp time.Time) string {
	payload := normEmail(email) + "\x00" + name + "\x00" + strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, s.jwtKey)
	mac.Write([]byte("register\x00" + payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Service) checkRegisterToken(token, email string) (name string, ok bool) {
	p, sig, found := strings.Cut(token, ".")
	payload, err1 := base64.RawURLEncoding.DecodeString(p)
	want, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !found || err1 != nil || err2 != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, s.jwtKey)
	mac.Write([]byte("register\x00" + string(payload)))
	if !hmac.Equal(want, mac.Sum(nil)) {
		return "", false
	}
	parts := strings.Split(string(payload), "\x00")
	if len(parts) != 3 || parts[0] != normEmail(email) {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || s.now().Unix() > exp {
		return "", false
	}
	return parts[1], true
}

// handleRegisterStart is the first step of registration in current apps.
// There is no email to verify (the KumoKeep account is), so the token comes
// back right away and the app goes on to set the master password.
func (s *Service) handleRegisterStart(w http.ResponseWriter, r *http.Request) {
	if !s.unauthByIP.allow(s.ClientIP(r)) {
		s.fail(w, r, errRateLimited)
		return
	}
	var req struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if _, _, err := s.registrationUser(r.Context(), req.Email); err != nil {
		s.fail(w, r, err)
		return
	}
	token := s.registerToken(req.Email, clip(strings.TrimSpace(req.Name), 100), s.now().Add(RegistrationWindow))
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeJSON(w, http.StatusOK, token)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(token))
}

type kdfData struct {
	Kdf         *int   `json:"kdf"`
	KdfType     *int   `json:"kdfType"`
	Iterations  *int   `json:"kdfIterations"`
	Iterations2 *int   `json:"iterations"`
	Memory      *int64 `json:"kdfMemory"`
	Memory2     *int64 `json:"memory"`
	Parallelism *int64 `json:"kdfParallelism"`
	Parallel2   *int64 `json:"parallelism"`
}

func first[T any](vs ...*T) *T {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

// settings validates KDF settings: the server can't check the key
// derivation, but it refuses weak or absurd parameters.
func (k kdfData) settings() (kdf, iter int, mem, par sql.NullInt64, err error) {
	t, it := first(k.Kdf, k.KdfType), first(k.Iterations, k.Iterations2)
	m, p := first(k.Memory, k.Memory2), first(k.Parallelism, k.Parallel2)
	if t == nil || it == nil {
		return 0, 0, mem, par, badRequest("Missing KDF settings.")
	}
	switch *t {
	case kdfPBKDF2:
		if *it < 100_000 || *it > 10_000_000 {
			return 0, 0, mem, par, badRequest("PBKDF2 needs at least 100,000 iterations.")
		}
		return *t, *it, mem, par, nil
	case kdfArgon2id:
		if *it < 2 || *it > 10 || m == nil || *m < 15 || *m > 1024 || p == nil || *p < 1 || *p > 16 {
			return 0, 0, mem, par, badRequest("Argon2id needs 2-10 iterations, 15-1024 MiB of memory and 1-16 threads.")
		}
		return *t, *it, sql.NullInt64{Int64: *m, Valid: true}, sql.NullInt64{Int64: *p, Valid: true}, nil
	}
	return 0, 0, mem, par, badRequest("Unknown KDF.")
}

// registerRequest covers both shapes the apps send: the older flat one and
// the current one with masterPasswordAuthentication/Unlock.
type registerRequest struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Hint  string `json:"masterPasswordHint"`
	Token string `json:"emailVerificationToken"`

	kdfData
	MasterPasswordHash string `json:"masterPasswordHash"`
	Key                string `json:"key"`
	UserSymmetricKey   string `json:"userSymmetricKey"`

	Auth *struct {
		Kdf  kdfData `json:"kdf"`
		Salt string  `json:"salt"`
		Hash string  `json:"masterPasswordAuthenticationHash"`
	} `json:"masterPasswordAuthentication"`
	Unlock *struct {
		Kdf   kdfData `json:"kdf"`
		Salt  string  `json:"salt"`
		Key   string  `json:"masterKeyWrappedUserKey"`
		KeyID string  `json:"containedKeyId"`
	} `json:"masterPasswordUnlock"`

	Keys *struct {
		PublicKey           string `json:"publicKey"`
		EncryptedPrivateKey string `json:"encryptedPrivateKey"`
	} `json:"keys"`
	UserAsymmetricKeys *struct {
		PublicKey           string `json:"publicKey"`
		EncryptedPrivateKey string `json:"encryptedPrivateKey"`
	} `json:"userAsymmetricKeys"`
}

// handleRegister creates the vault account (both registration endpoints).
func (s *Service) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.unauthByIP.allow(s.ClientIP(r)) {
		s.fail(w, r, errRateLimited)
		return
	}
	var req registerRequest
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	userID, username, err := s.registrationUser(ctx, req.Email)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := clip(strings.TrimSpace(req.Name), 100)
	if req.Token != "" {
		tokenName, ok := s.checkRegisterToken(req.Token, req.Email)
		if !ok {
			s.fail(w, r, badRequest("The registration expired. Start again."))
			return
		}
		if name == "" {
			name = tokenName
		}
	}
	if name == "" {
		name = username
	}

	hash, userKey, kdf, keyID := req.MasterPasswordHash, firstNonEmpty(req.Key, req.UserSymmetricKey), req.kdfData, sql.NullString{}
	if req.Auth != nil && req.Unlock != nil {
		email := normEmail(req.Email)
		if req.Auth.Salt != email || req.Unlock.Salt != email {
			s.fail(w, r, badRequest("The key salt must be the email address."))
			return
		}
		hash, userKey, kdf = req.Auth.Hash, req.Unlock.Key, req.Auth.Kdf
		if validKeyID(req.Unlock.KeyID) {
			keyID = sql.NullString{String: req.Unlock.KeyID, Valid: true}
		}
	}
	keys := req.Keys
	if keys == nil {
		keys = req.UserAsymmetricKeys
	}
	if hash == "" || userKey == "" || keys == nil || keys.PublicKey == "" || keys.EncryptedPrivateKey == "" {
		s.fail(w, r, badRequest("The registration is missing keys. Update the app and try again."))
		return
	}
	kdfType, iter, mem, par, err := kdf.settings()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pwHash, err := auth.HashPassword(hash)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO vault_accounts (user_id, email, name, password_hash, password_hint, kdf, kdf_iterations, kdf_memory,
			kdf_parallelism, user_key, key_id, public_key, private_key, security_stamp, revision_ms, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, normEmail(req.Email), name, pwHash, clip(req.Hint, 200), kdfType, iter, mem, par,
		userKey, keyID, keys.PublicKey, keys.EncryptedPrivateKey, newStamp(), now.UnixMilli(), now.UnixMilli(), now.UnixMilli())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			s.fail(w, r, badRequest("A vault account with this email already exists."))
			return
		}
		s.fail(w, r, err)
		return
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_registrations WHERE user_id = ?`, userID); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := tx.Commit(); err != nil {
		s.fail(w, r, err)
		return
	}
	s.log.Info("vault: account created", "user", userID)
	writeJSON(w, http.StatusOK, map[string]any{"object": "register", "captchaBypassToken": ""})
}

// validKeyID checks the apps' key id format: 32 lowercase hex characters.
func validKeyID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// form reads a token request field: the apps send snake_case, some older
// ones without underscores, in any case.
func form(r *http.Request, name string) string {
	if v := r.PostForm.Get(name); v != "" {
		return v
	}
	flat := strings.ReplaceAll(name, "_", "")
	for k, vs := range r.PostForm {
		if len(vs) > 0 && (strings.EqualFold(k, name) || strings.EqualFold(k, flat)) {
			return vs[0]
		}
	}
	return ""
}

var errBadLogin = &apiError{status: http.StatusBadRequest, message: "Username or password is incorrect. Try again.", grant: "invalid_grant"}

// dummyHash keeps a failed login for an unknown email as slow as one for a
// known email.
var dummyHash, _ = auth.HashPassword("kumokeep-vault-timing")

// handleToken is the sign-in endpoint (OAuth-style): the password grant with
// the master password hash, and the refresh grant.
func (s *Service) handleToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		s.fail(w, r, badRequest("Invalid sign-in request."))
		return
	}
	ip := s.ClientIP(r)
	ctx := r.Context()
	switch form(r, "grant_type") {
	case "refresh_token":
		if !s.unauthByIP.allow(ip) {
			s.fail(w, r, errRateLimited)
			return
		}
		refresh := form(r, "refresh_token")
		a, d, err := s.refresh(ctx, refresh)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		t := s.accessToken(a, d, form(r, "client_id"))
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": t.Access, "expires_in": t.Expires, "token_type": "Bearer", "refresh_token": refresh,
			"scope": "api offline_access",
		})

	case "password":
		email := normEmail(form(r, "username"))
		if !s.loginByIP.allow(ip) || !s.loginByAccount.allow(email) {
			s.fail(w, r, errRateLimited)
			return
		}
		if scope := form(r, "scope"); scope != "" && !strings.Contains(scope, "api") {
			s.fail(w, r, badRequest("Invalid scope."))
			return
		}
		a, err := s.accountByEmail(ctx, email)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.fail(w, r, err)
			return
		}
		if a == nil {
			auth.VerifyPassword(form(r, "password"), dummyHash)
			s.fail(w, r, errBadLogin)
			return
		}
		ok, _, err := auth.VerifyPassword(form(r, "password"), a.PasswordHash)
		if err != nil || !ok {
			s.log.Info("vault: failed sign-in", "user", a.UserID, "ip", ip)
			s.fail(w, r, errBadLogin)
			return
		}
		var disabled bool
		if err := s.db.QueryRowContext(ctx, `SELECT disabled_at IS NOT NULL FROM users WHERE id = ?`, a.UserID).Scan(&disabled); err != nil || disabled {
			s.fail(w, r, errBadLogin)
			return
		}
		remember, err := s.checkTwoFactor(ctx, a, r)
		if err != nil {
			if err != errTwoFactorRequired {
				s.log.Info("vault: failed two-step login", "user", a.UserID, "ip", ip)
			}
			s.fail(w, r, err)
			return
		}
		s.loginByAccount.reset(email)
		typ, _ := strconv.Atoi(form(r, "device_type"))
		d, refresh, err := s.signIn(ctx, a, form(r, "device_identifier"), form(r, "device_name"), typ)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.log.Info("vault: signed in", "user", a.UserID, "device", d.Name, "ip", ip)
		t := s.accessToken(a, d, form(r, "client_id"))
		resp := s.loginResponse(a, t, refresh)
		if remember {
			token, err := s.rememberDevice(ctx, d)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			resp["TwoFactorToken"] = token
		}
		writeJSON(w, http.StatusOK, resp)

	default:
		s.fail(w, r, &apiError{status: http.StatusBadRequest, message: "This sign-in method isn't supported.", grant: "unsupported_grant_type"})
	}
}

// loginResponse is what the apps need to unlock the vault after signing in.
func (s *Service) loginResponse(a *account, t tokens, refresh string) map[string]any {
	k := kdfJSON(a.Kdf, a.KdfIterations, a.KdfMemory, a.KdfParallelism)
	unlock := map[string]any{
		"Kdf": map[string]any{
			"KdfType": a.Kdf, "Iterations": a.KdfIterations, "Memory": k["kdfMemory"], "Parallelism": k["kdfParallelism"],
		},
		"MasterKeyEncryptedUserKey": a.UserKey,
		"MasterKeyWrappedUserKey":   a.UserKey,
		"Salt":                      a.Email,
	}
	return map[string]any{
		"access_token": t.Access, "expires_in": t.Expires, "token_type": "Bearer", "refresh_token": refresh,
		"scope":                "api offline_access",
		"Key":                  a.UserKey,
		"PrivateKey":           a.PrivateKey,
		"Kdf":                  a.Kdf,
		"KdfIterations":        a.KdfIterations,
		"KdfMemory":            k["kdfMemory"],
		"KdfParallelism":       k["kdfParallelism"],
		"ResetMasterPassword":  false,
		"ForcePasswordReset":   false,
		"MasterPasswordPolicy": map[string]any{"Object": "masterPasswordPolicy"},
		"AccountKeys":          accountKeys(a),
		"UserDecryptionOptions": map[string]any{
			"HasMasterPassword": true, "MasterPasswordUnlock": unlock, "Object": "userDecryptionOptions",
		},
	}
}

func accountKeys(a *account) map[string]any {
	return map[string]any{
		"publicKeyEncryptionKeyPair": map[string]any{
			"wrappedPrivateKey": a.PrivateKey, "publicKey": a.PublicKey, "signedPublicKey": nil,
			"object": "publicKeyEncryptionKeyPair",
		},
		"securityState":    nil,
		"signatureKeyPair": nil,
		"object":           "privateKeys",
	}
}

// handleKnownDevice says whether this app was signed in here before (apps
// use it to decide on new-device checks).
func (s *Service) handleKnownDevice(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimRight(r.Header.Get("X-Request-Email"), "=")
	email, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		email, _ = base64.RawStdEncoding.DecodeString(raw)
	}
	var known bool
	err = s.db.QueryRowContext(r.Context(), `
		SELECT EXISTS (SELECT 1 FROM vault_devices d JOIN vault_accounts a ON a.user_id = d.user_id
		WHERE a.email = ? AND d.identifier = ?)`, normEmail(string(email)), r.Header.Get("X-Device-Identifier")).Scan(&known)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, known)
}
