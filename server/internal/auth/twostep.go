package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
	"github.com/andrei-soimu/KumoKeep/server/internal/totp"
)

// Two-step sign-in (docs/ARCHITECTURE.md#two-step-sign-in): once the
// password is right, an account with an authenticator app or a passkey gets
// a pending sign-in instead of a session, finished with a code, a passkey
// or a one-time recovery code. Changes on the Security page ask for the
// password again.

// Second steps, as the API names them.
const (
	MethodTOTP     = "totp"
	MethodPasskey  = "passkey"
	MethodRecovery = "recovery_code"
)

const (
	secondStepTTL   = 5 * time.Minute
	totpSetupTTL    = 10 * time.Minute
	maxStepAttempts = 5 // per pending sign-in
	recoveryCount   = 10
	totpIssuer      = "KumoKeep"

	// Wrong codes and passwords per account, across sign-ins, so signing in
	// again with the password doesn't buy more guesses.
	failureLimit  = 10
	failureWindow = 15 * time.Minute
)

var (
	ErrWrongPassword    = apperr.New("wrong_password", "wrong password")
	ErrLoginExpired     = apperr.New("login_expired", "the sign-in expired; start again")
	ErrWrongCode        = apperr.New("wrong_two_step_code", "the code is wrong or was already used")
	ErrTOTPOn           = apperr.New("bad_request", "the authenticator app is already set up")
	ErrTOTPSetupExpired = apperr.New("two_factor_setup_expired", "the set-up expired; start again")
	ErrTwoStepOff       = apperr.New("bad_request", "two-step sign-in is off")
	// ErrTooManyAttempts: wait for RetryAfter.
	ErrTooManyAttempts = errors.New("too many attempts")
)

// RetryAfter is how long ErrTooManyAttempts lasts at most.
const RetryAfter = failureWindow

// SecondStepRequired is Login's answer when the password is right and the
// account has two-step sign-in: finish with FinishSecondStep or a passkey.
type SecondStepRequired struct {
	Token     string
	Methods   []string
	ExpiresAt time.Time
}

func (e *SecondStepRequired) Error() string { return "second step required" }

// failures counts wrong codes and passwords per key in a sliding window.
type failures struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func (f *failures) blocked(key string, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.recent(key, now)) >= failureLimit
}

func (f *failures) add(key string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string][]time.Time{}
	}
	f.m[key] = append(f.recent(key, now), now)
}

func (f *failures) recent(key string, now time.Time) []time.Time {
	ts := f.m[key]
	i := 0
	for i < len(ts) && now.Sub(ts[i]) >= failureWindow {
		i++
	}
	if i == len(ts) {
		delete(f.m, key)
		return nil
	}
	f.m[key] = ts[i:]
	return ts[i:]
}

// Methods returns the second steps the user has set up, empty when
// two-step sign-in is off. Recovery codes count only alongside another.
func (s *Service) Methods(ctx context.Context, userID string) ([]string, error) {
	var hasTOTP, hasPasskey, hasRecovery bool
	err := s.db.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM user_totp WHERE user_id = ?1),
		EXISTS (SELECT 1 FROM passkeys WHERE user_id = ?1),
		EXISTS (SELECT 1 FROM recovery_codes WHERE user_id = ?1 AND used_at IS NULL)`, userID).
		Scan(&hasTOTP, &hasPasskey, &hasRecovery)
	if err != nil {
		return nil, err
	}
	m := []string{}
	if hasTOTP {
		m = append(m, MethodTOTP)
	}
	if hasPasskey {
		m = append(m, MethodPasskey)
	}
	if len(m) > 0 && hasRecovery {
		m = append(m, MethodRecovery)
	}
	return m, nil
}

// HasTwoStep reports whether the user has a second step set up.
func (s *Service) HasTwoStep(ctx context.Context, userID string) (bool, error) {
	m, err := s.Methods(ctx, userID)
	return len(m) > 0, err
}

// challenge is a pending sign-in or passkey ceremony.
type challenge struct {
	hash     []byte
	userID   sql.NullString
	purpose  string
	webauthn sql.NullString
	device   sql.NullString // device_second_step: the device to create, JSON
	attempts int
}

func (s *Service) newChallenge(ctx context.Context, userID, purpose string, ttl time.Duration, webauthn []byte) (string, time.Time, error) {
	token, hash, err := NewToken()
	if err != nil {
		return "", time.Time{}, err
	}
	exp := s.now().Add(ttl)
	_, err = s.db.ExecContext(ctx, `INSERT INTO login_challenges (token_hash, user_id, purpose, webauthn, expires_at)
		VALUES (?, ?, ?, ?, ?)`, hash, sql.NullString{String: userID, Valid: userID != ""}, purpose,
		sql.NullString{String: string(webauthn), Valid: webauthn != nil}, exp.Unix())
	return token, exp, err
}

// challenge finds a live challenge with one of the purposes.
func (s *Service) challenge(ctx context.Context, token string, purposes ...string) (challenge, error) {
	c := challenge{hash: HashToken(token)}
	err := s.db.QueryRowContext(ctx, `SELECT user_id, purpose, webauthn, device, attempts FROM login_challenges
		WHERE token_hash = ? AND expires_at > ?`, c.hash, s.now().Unix()).Scan(&c.userID, &c.purpose, &c.webauthn, &c.device, &c.attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrLoginExpired
	}
	if err != nil {
		return c, err
	}
	for _, p := range purposes {
		if c.purpose == p {
			return c, nil
		}
	}
	return c, ErrLoginExpired
}

func (s *Service) deleteChallenge(ctx context.Context, c challenge) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_challenges WHERE token_hash = ?`, c.hash); err != nil {
		s.log.Warn("delete login challenge failed", "err", err)
	}
}

// failedStep counts a wrong second step: the pending sign-in ends after a
// few, and the account's failures add up across sign-ins.
func (s *Service) failedStep(ctx context.Context, c challenge, method string, meta ClientMeta) {
	if c.userID.Valid {
		s.fails.add("step:"+c.userID.String, s.now())
	}
	if c.attempts+1 >= maxStepAttempts {
		s.deleteChallenge(ctx, c)
	} else if _, err := s.db.ExecContext(ctx, `UPDATE login_challenges SET attempts = attempts + 1 WHERE token_hash = ?`, c.hash); err != nil {
		s.log.Warn("count login attempt failed", "err", err)
	}
	s.Audit(ctx, c.userID.String, "login.second_step_failed", meta, map[string]any{"method": method})
}

// startSecondStep is where Login stops for accounts with two-step sign-in.
func (s *Service) startSecondStep(ctx context.Context, u store.User, methods []string, meta ClientMeta) error {
	token, exp, err := s.newChallenge(ctx, u.ID, "second_step", secondStepTTL, nil)
	if err != nil {
		return err
	}
	s.Audit(ctx, u.ID, "login.password_ok", meta, nil)
	return &SecondStepRequired{Token: token, Methods: methods, ExpiresAt: exp.UTC()}
}

// FinishSecondStep checks an authenticator or recovery code for a pending
// sign-in and creates the session.
func (s *Service) FinishSecondStep(ctx context.Context, token, method, code string, meta ClientMeta) (string, store.User, error) {
	c, detail, err := s.checkSecondStep(ctx, token, "second_step", method, code, meta)
	if err != nil {
		return "", store.User{}, err
	}
	return s.finishLogin(ctx, c, c.userID.String, meta, detail)
}

// checkSecondStep checks an authenticator or recovery code for a pending
// sign-in with this purpose, counting wrong ones. It returns the challenge
// and the audit detail for the sign-in.
func (s *Service) checkSecondStep(ctx context.Context, token, purpose, method, code string, meta ClientMeta) (challenge, map[string]any, error) {
	c, err := s.challenge(ctx, token, purpose)
	if err != nil {
		return c, nil, err
	}
	userID := c.userID.String
	if s.fails.blocked("step:"+userID, s.now()) {
		return c, nil, ErrTooManyAttempts
	}
	var ok bool
	switch method {
	case MethodTOTP:
		ok, err = s.useTOTP(ctx, userID, code)
	case MethodRecovery:
		ok, err = s.useRecoveryCode(ctx, userID, code)
	default:
		return c, nil, apperr.New("bad_request", "unknown method")
	}
	if err != nil {
		return c, nil, err
	}
	if !ok {
		s.failedStep(ctx, c, method, meta)
		return c, nil, ErrWrongCode
	}
	detail := map[string]any{"method": method}
	if method == MethodRecovery {
		left, err := s.recoveryLeft(ctx, userID)
		if err != nil {
			return c, nil, err
		}
		detail["recovery_codes_left"] = left
	}
	return c, detail, nil
}

// finishLogin ends a pending sign-in with a session.
func (s *Service) finishLogin(ctx context.Context, c challenge, userID string, meta ClientMeta, detail map[string]any) (string, store.User, error) {
	s.deleteChallenge(ctx, c)
	u, err := s.q.GetUserByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", store.User{}, ErrLoginExpired
	}
	if err != nil {
		return "", store.User{}, err
	}
	if u.DisabledAt.Valid {
		return "", store.User{}, ErrInvalidCredentials
	}
	session, err := s.createSession(ctx, s.q, u.ID, meta)
	if err != nil {
		return "", store.User{}, err
	}
	s.Audit(ctx, u.ID, "login.success", meta, detail)
	return session, u, nil
}

// useTOTP checks a code and marks its time step used, so it works once even
// for two sign-ins at the same moment.
func (s *Service) useTOTP(ctx context.Context, userID, code string) (bool, error) {
	var secret []byte
	var last int64
	err := s.db.QueryRowContext(ctx, `SELECT secret, last_step FROM user_totp WHERE user_id = ?`, userID).Scan(&secret, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	step, ok := totp.Match(secret, code, s.now(), last)
	if !ok {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE user_totp SET last_step = ? WHERE user_id = ? AND last_step < ?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Recovery codes: ten groups of 5+5 base32 characters (50 bits each).
var recoveryB32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func normRecovery(code string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(code)))
}

func hashRecovery(code string) []byte {
	h := sha256.Sum256([]byte(normRecovery(code)))
	return h[:]
}

func (s *Service) useRecoveryCode(ctx context.Context, userID, code string) (bool, error) {
	if len(normRecovery(code)) != 10 {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		s.now().Unix(), userID, hashRecovery(code))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Service) recoveryLeft(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

// newRecoveryCodes replaces the user's recovery codes and returns the new
// ones (shown once).
func newRecoveryCodes(ctx context.Context, tx *sql.Tx, userID string) ([]string, error) {
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	codes := make([]string, recoveryCount)
	for i := range codes {
		b := make([]byte, 7)
		rand.Read(b)
		c := recoveryB32.EncodeToString(b)[:10]
		codes[i] = c[:5] + "-" + c[5:]
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, hashRecovery(c)); err != nil {
			return nil, err
		}
	}
	return codes, nil
}

// turnedOn runs in the transaction that adds a second step. When it's the
// first one, it makes recovery codes and signs out the account's other
// browsers, and returns the codes.
func (s *Service) turnedOn(ctx context.Context, tx *sql.Tx, userID string, keepSession []byte, first bool) ([]string, error) {
	if !first {
		return nil, nil
	}
	codes, err := newRecoveryCodes(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, keepSession); err != nil {
		return nil, err
	}
	return codes, nil
}

// turnedOff runs in the transaction that removes a second step: with none
// left, the recovery codes go too.
func turnedOff(ctx context.Context, tx *sql.Tx, userID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?1
		AND NOT EXISTS (SELECT 1 FROM user_totp WHERE user_id = ?1)
		AND NOT EXISTS (SELECT 1 FROM passkeys WHERE user_id = ?1)`, userID)
	return err
}

// CheckPassword proves the account password again before a change on the
// Security page. Wrong passwords count toward a per-account limit.
func (s *Service) CheckPassword(ctx context.Context, u store.User, password string) error {
	key := "password:" + u.ID
	if s.fails.blocked(key, s.now()) {
		return ErrTooManyAttempts
	}
	current, err := s.q.GetUserByID(ctx, u.ID)
	if err != nil {
		return err
	}
	ok, _, err := VerifyPassword(password, current.PasswordHash)
	if err != nil {
		return err
	}
	if !ok {
		s.fails.add(key, s.now())
		return ErrWrongPassword
	}
	return nil
}

// TwoStep is what the Security page shows.
type TwoStep struct {
	TOTP              bool
	Passkeys          []Passkey
	RecoveryCodesLeft int
}

func (s *Service) TwoStepStatus(ctx context.Context, userID string) (TwoStep, error) {
	var t TwoStep
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = ?)`, userID).Scan(&t.TOTP); err != nil {
		return t, err
	}
	var err error
	if t.Passkeys, err = s.Passkeys(ctx, userID); err != nil {
		return t, err
	}
	t.RecoveryCodesLeft, err = s.recoveryLeft(ctx, userID)
	return t, err
}

// TOTPSetup is a new authenticator secret waiting for its first code.
type TOTPSetup struct {
	totp.Setup
	ExpiresAt time.Time
}

// StartTOTP makes a new authenticator secret, once the password checks out.
// It takes effect only when a code confirms it.
func (s *Service) StartTOTP(ctx context.Context, u store.User, password string) (TOTPSetup, error) {
	if err := s.CheckPassword(ctx, u, password); err != nil {
		return TOTPSetup{}, err
	}
	var on bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_totp WHERE user_id = ?)`, u.ID).Scan(&on); err != nil {
		return TOTPSetup{}, err
	}
	if on {
		return TOTPSetup{}, ErrTOTPOn
	}
	secret := totp.NewSecret()
	exp := s.now().Add(totpSetupTTL)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO user_totp_setup (user_id, secret, expires_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, expires_at = excluded.expires_at`,
		u.ID, secret, exp.Unix()); err != nil {
		return TOTPSetup{}, err
	}
	setup, err := totp.NewSetup(secret, totpIssuer, u.Username)
	if err != nil {
		return TOTPSetup{}, err
	}
	return TOTPSetup{Setup: setup, ExpiresAt: exp.UTC()}, nil
}

// EnableTOTP turns the authenticator app on once a code from the new secret
// checks out. If it's the first second step, it returns recovery codes and
// signs out the account's other browsers (keepSession is this one's token).
func (s *Service) EnableTOTP(ctx context.Context, userID, code, keepSession string, meta ClientMeta) ([]string, error) {
	key := "step:" + userID
	if s.fails.blocked(key, s.now()) {
		return nil, ErrTooManyAttempts
	}
	var secret []byte
	err := s.db.QueryRowContext(ctx, `SELECT secret FROM user_totp_setup WHERE user_id = ? AND expires_at > ?`,
		userID, s.now().Unix()).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTOTPSetupExpired
	}
	if err != nil {
		return nil, err
	}
	step, ok := totp.Match(secret, code, s.now(), 0)
	if !ok {
		s.fails.add(key, s.now())
		return nil, ErrWrongCode
	}
	on, err := s.HasTwoStep(ctx, userID)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_totp (user_id, secret, last_step, created_at) VALUES (?, ?, ?, ?)`,
		userID, secret, step, s.now().Unix()); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_totp_setup WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	codes, err := s.turnedOn(ctx, tx, userID, HashToken(keepSession), !on)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.Audit(ctx, userID, "two_step.totp_added", meta, nil)
	return codes, nil
}

// DisableTOTP removes the authenticator app (password required).
func (s *Service) DisableTOTP(ctx context.Context, u store.User, password string, meta ClientMeta) error {
	if err := s.CheckPassword(ctx, u, password); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = ?`, u.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrTwoStepOff
	}
	if err := turnedOff(ctx, tx, u.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Audit(ctx, u.ID, "two_step.totp_removed", meta, nil)
	return nil
}

// RegenerateRecoveryCodes replaces the recovery codes (password required).
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, u store.User, password string, meta ClientMeta) ([]string, error) {
	if err := s.CheckPassword(ctx, u, password); err != nil {
		return nil, err
	}
	on, err := s.HasTwoStep(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, ErrTwoStepOff
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	codes, err := newRecoveryCodes(ctx, tx, u.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.Audit(ctx, u.ID, "two_step.recovery_codes_replaced", meta, nil)
	return codes, nil
}

// UserByUsername finds a user (admin CLI).
func (s *Service) UserByUsername(ctx context.Context, username string) (store.User, error) {
	u, err := s.q.GetUserByUsername(ctx, strings.ToLower(strings.TrimSpace(username)))
	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrUnknownUser
	}
	return u, err
}

// ResetTwoStep turns two-step sign-in off for a user who lost every second
// step and recovery code (admin CLI).
func (s *Service) ResetTwoStep(ctx context.Context, userID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM user_totp WHERE user_id = ?`,
		`DELETE FROM user_totp_setup WHERE user_id = ?`,
		`DELETE FROM passkeys WHERE user_id = ?`,
		`DELETE FROM recovery_codes WHERE user_id = ?`,
		`DELETE FROM login_challenges WHERE user_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, q, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// cleanupTwoStep removes expired pending sign-ins and set-ups.
func (s *Service) cleanupTwoStep(ctx context.Context) error {
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM login_challenges WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_totp_setup WHERE expires_at <= ?`, now)
	return err
}
