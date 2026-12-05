package vault

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// Two-step login with authenticator codes (TOTP, RFC 6238: HMAC-SHA1,
// 30-second steps, 6 digits), set up from the web app's Passwords page.
// The apps ask for the code when sign-in answers "two factor required",
// and can send a recovery code instead, or a remember token from an
// earlier sign-in on the same device.

// Provider numbers in the apps' protocol.
const (
	tfAuthenticator = 0
	tfRemember      = 5
	tfRecoveryCode  = 8
)

const (
	totpPeriod     = 30
	setupTTL       = 10 * time.Minute
	rememberTTL    = 30 * 24 * time.Hour
	totpIssuer     = "KumoKeep"
	recoveryLength = 20 // bytes, 32 base32 characters
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

var (
	ErrTwoFactorOn           = apperr.New("bad_request", "two-step login is already on")
	ErrTwoFactorSetupExpired = apperr.New("two_factor_setup_expired", "the set-up expired; start again")
	ErrWrongTwoFactorCode    = apperr.New("wrong_two_factor_code", "wrong authenticator code")

	// errTwoFactorRequired makes the apps ask for a code.
	errTwoFactorRequired = &apiError{status: http.StatusBadRequest, message: "Two factor required.", grant: "invalid_grant",
		extra: map[string]any{
			"TwoFactorProviders":   []string{strconv.Itoa(tfAuthenticator)},
			"TwoFactorProviders2":  map[string]any{strconv.Itoa(tfAuthenticator): nil},
			"MasterPasswordPolicy": map[string]any{"Object": "masterPasswordPolicy"},
		}}
	errBadTwoFactorCode = badRequest("The two-step login code is wrong or was already used. Wait for the next one and try again.")
)

func totpCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	h := m.Sum(nil)
	off := h[len(h)-1] & 0x0f
	v := binary.BigEndian.Uint32(h[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

// matchTOTP returns the time step a code belongs to: the current one or
// one either side (clock drift), and only steps after lastStep, so a code
// works once.
func matchTOTP(secret []byte, code string, now time.Time, lastStep int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	for _, st := range []int64{cur - 1, cur, cur + 1} {
		if st > lastStep && hmac.Equal([]byte(totpCode(secret, st)), []byte(code)) {
			return st, true
		}
	}
	return 0, false
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

// normRecovery ignores spaces, dashes and case in a recovery code.
func normRecovery(c string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(c)))
}

// checkTwoFactor runs at sign-in once the password is right. It returns
// whether the app asked to remember this device.
func (s *Service) checkTwoFactor(ctx context.Context, a *account, r *http.Request) (bool, error) {
	var secret, recovery []byte
	var last int64
	err := s.db.QueryRowContext(ctx, `SELECT totp_secret, last_step, recovery_hash FROM vault_two_factor WHERE user_id = ?`,
		a.UserID).Scan(&secret, &last, &recovery)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	token := strings.TrimSpace(form(r, "two_factor_token"))
	provider := tfAuthenticator
	if p := form(r, "two_factor_provider"); p != "" {
		if provider, err = strconv.Atoi(p); err != nil {
			return false, errTwoFactorRequired
		}
	}
	if token == "" {
		return false, errTwoFactorRequired
	}
	switch provider {
	case tfAuthenticator:
		step, ok := matchTOTP(secret, token, s.now(), last)
		if !ok {
			return false, errBadTwoFactorCode
		}
		// Only one sign-in can use a step, even at the same moment.
		res, err := s.db.ExecContext(ctx, `UPDATE vault_two_factor SET last_step = ? WHERE user_id = ? AND last_step < ?`,
			step, a.UserID, step)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return false, errBadTwoFactorCode
		}

	case tfRemember:
		var ok bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM vault_devices WHERE user_id = ? AND identifier = ?
			AND remember_hash = ? AND remember_expires > ?)`,
			a.UserID, form(r, "device_identifier"), hashToken(token), s.now().UnixMilli()).Scan(&ok)
		if err != nil {
			return false, err
		}
		if !ok {
			return false, errTwoFactorRequired // the app then asks for a code
		}
		return false, nil

	case tfRecoveryCode:
		if !hmac.Equal(hashToken(normRecovery(token)), recovery) {
			return false, errBadTwoFactorCode
		}
		// The recovery code turns two-step login off, like losing the
		// authenticator would require; the user sets it up again.
		if err := s.disableTwoFactor(ctx, a.UserID); err != nil {
			return false, err
		}
		s.log.Warn("vault: recovery code used, two-step login turned off", "user", a.UserID)
		return false, nil

	default:
		return false, errTwoFactorRequired
	}
	return form(r, "two_factor_remember") == "1", nil
}

// rememberDevice gives a device a token that skips the code at its next
// sign-ins, for 30 days.
func (s *Service) rememberDevice(ctx context.Context, d device) (string, error) {
	b := make([]byte, 32)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	_, err := s.db.ExecContext(ctx, `UPDATE vault_devices SET remember_hash = ?, remember_expires = ? WHERE id = ?`,
		hashToken(token), s.now().Add(rememberTTL).UnixMilli(), d.ID)
	return token, err
}

func (s *Service) disableTwoFactor(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM vault_two_factor WHERE user_id = ?`,
		`DELETE FROM vault_two_factor_setup WHERE user_id = ?`,
		`UPDATE vault_devices SET remember_hash = NULL, remember_expires = NULL WHERE user_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, userID); err != nil {
			return err
		}
	}
	if err := s.touch(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// TwoFactorSetup is what the web app shows to add the vault to an
// authenticator app.
type TwoFactorSetup struct {
	Secret    string // base32, for typing in
	URI       string // otpauth://, in the QR code
	QRSize    int
	QRModules string // QRSize×QRSize of "1" (dark) and "0", row by row
	ExpiresAt time.Time
}

// StartTwoFactor makes a new authenticator secret, once the browser proves
// the master password. It takes effect only when a code confirms it.
func (s *Service) StartTwoFactor(ctx context.Context, userID, hash string) (TwoFactorSetup, error) {
	a, err := s.checkMasterPassword(ctx, userID, hash)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	if a.TwoFactor {
		return TwoFactorSetup{}, ErrTwoFactorOn
	}
	secret := make([]byte, 20)
	rand.Read(secret)
	exp := s.now().Add(setupTTL)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO vault_two_factor_setup (user_id, totp_secret, expires_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET totp_secret = excluded.totp_secret, expires_at = excluded.expires_at`,
		userID, secret, exp.UnixMilli()); err != nil {
		return TwoFactorSetup{}, err
	}
	enc := b32.EncodeToString(secret)
	uri := "otpauth://totp/" + url.PathEscape(totpIssuer+":"+a.Email) + "?" + url.Values{
		"secret": {enc}, "issuer": {totpIssuer}, // SHA-1, 6 digits and 30 s are the defaults
	}.Encode()
	code, err := qr.Encode(uri, qr.M)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	var mods strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				mods.WriteByte('1')
			} else {
				mods.WriteByte('0')
			}
		}
	}
	return TwoFactorSetup{Secret: enc, URI: uri, QRSize: code.Size, QRModules: mods.String(), ExpiresAt: exp.UTC()}, nil
}

// EnableTwoFactor turns two-step login on once a code from the new secret
// checks out, and returns the recovery code (shown once; only its hash is
// kept).
func (s *Service) EnableTwoFactor(ctx context.Context, userID, code string) (string, error) {
	a, err := s.accountByUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoVault
	}
	if err != nil {
		return "", err
	}
	if !s.loginByAccount.allow(a.Email) {
		return "", errTooManyAttempts
	}
	var secret []byte
	err = s.db.QueryRowContext(ctx, `SELECT totp_secret FROM vault_two_factor_setup WHERE user_id = ? AND expires_at > ?`,
		userID, s.now().UnixMilli()).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrTwoFactorSetupExpired
	}
	if err != nil {
		return "", err
	}
	step, ok := matchTOTP(secret, code, s.now(), 0)
	if !ok {
		return "", ErrWrongTwoFactorCode
	}
	raw := make([]byte, recoveryLength)
	rand.Read(raw)
	recovery := b32.EncodeToString(raw)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO vault_two_factor (user_id, totp_secret, last_step, recovery_hash, created_at)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT (user_id) DO UPDATE SET totp_secret = excluded.totp_secret,
		last_step = excluded.last_step, recovery_hash = excluded.recovery_hash, created_at = excluded.created_at`,
		userID, secret, step, hashToken(recovery), s.now().UnixMilli()); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_two_factor_setup WHERE user_id = ?`, userID); err != nil {
		return "", err
	}
	if err := s.touch(ctx, tx, userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.loginByAccount.reset(a.Email)
	s.log.Info("vault: two-step login turned on", "user", userID)
	return groupsOf4(recovery), nil
}

// DisableTwoFactor turns two-step login off (master password required).
func (s *Service) DisableTwoFactor(ctx context.Context, userID, hash string) error {
	if _, err := s.checkMasterPassword(ctx, userID, hash); err != nil {
		return err
	}
	if err := s.disableTwoFactor(ctx, userID); err != nil {
		return err
	}
	s.log.Info("vault: two-step login turned off", "user", userID)
	return nil
}

func groupsOf4(s string) string {
	var parts []string
	for len(s) > 4 {
		parts = append(parts, s[:4])
		s = s[4:]
	}
	return strings.Join(append(parts, s), " ")
}
