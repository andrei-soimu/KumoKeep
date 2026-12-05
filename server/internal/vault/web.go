package vault

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

// For the KumoKeep web app (cookie sessions, under /api/v1/vault): the
// vault's status, allowing account creation, and signing out apps.

var (
	ErrDeviceNotFound      = apperr.New("not_found", "no such vault device")
	ErrNoVault             = apperr.New("not_found", "no vault account")
	ErrWrongMasterPassword = apperr.New("wrong_master_password", "wrong master password")
	ErrInvalidVaultKey     = apperr.New("bad_request", "the new user key isn't a valid encrypted key")
	errTooManyAttempts     = apperr.New("rate_limited", "too many attempts").With(map[string]any{"retry_after_seconds": 900})
)

// KDF is how the apps derive the master key from the master password
// (salted with the vault email).
type KDF struct {
	Type        int // 0 PBKDF2-SHA256, 1 Argon2id
	Iterations  int
	Memory      *int64 // Argon2id, MiB
	Parallelism *int64
}

type Status struct {
	Enabled          bool
	Email            string
	CreatedAt        time.Time
	Items            int
	Folders          int
	KDF              KDF
	TwoFactor        bool
	AttachmentBytes  int64 // counted in the storage quota
	Devices          []Device
	RegistrationOpen *time.Time // until when an app may create the account
}

type Device struct {
	ID         string
	Name       string
	Type       string
	CreatedAt  time.Time
	LastSeenAt time.Time
}

// Status reports the user's vault.
func (s *Service) Status(ctx context.Context, userID string) (Status, error) {
	var st Status
	a, err := s.accountByUser(ctx, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var exp int64
		err := s.db.QueryRowContext(ctx, `SELECT expires_at FROM vault_registrations WHERE user_id = ? AND expires_at > ?`,
			userID, s.now().UnixMilli()).Scan(&exp)
		if err == nil {
			t := time.UnixMilli(exp).UTC()
			st.RegistrationOpen = &t
		} else if !errors.Is(err, sql.ErrNoRows) {
			return st, err
		}
		return st, nil
	case err != nil:
		return st, err
	}
	st.Enabled, st.Email, st.CreatedAt = true, a.Email, time.UnixMilli(a.CreatedAt).UTC()
	st.KDF = KDF{Type: a.Kdf, Iterations: a.KdfIterations}
	st.TwoFactor = a.TwoFactor
	if a.KdfMemory.Valid {
		st.KDF.Memory = &a.KdfMemory.Int64
	}
	if a.KdfParallelism.Valid {
		st.KDF.Parallelism = &a.KdfParallelism.Int64
	}
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM vault_ciphers WHERE user_id = ?1 AND deleted_ms IS NULL),
		(SELECT count(*) FROM vault_folders WHERE user_id = ?1),
		(SELECT COALESCE(SUM(size), 0) FROM vault_attachments WHERE user_id = ?1)`, userID).Scan(&st.Items, &st.Folders, &st.AttachmentBytes); err != nil {
		return st, err
	}
	devices, err := s.devices(ctx, userID)
	if err != nil {
		return st, err
	}
	st.Devices = []Device{}
	for _, d := range devices {
		st.Devices = append(st.Devices, Device{
			ID: d.ID, Name: d.Name, Type: deviceTypeName(d.Type),
			CreatedAt: time.UnixMilli(d.CreatedAt).UTC(), LastSeenAt: time.UnixMilli(d.LastSeenAt).UTC(),
		})
	}
	return st, nil
}

// OpenRegistration lets the user create their vault account in an app for
// the next hour (with their KumoKeep email address).
func (s *Service) OpenRegistration(ctx context.Context, userID string) (time.Time, error) {
	exp := s.now().Add(RegistrationWindow)
	_, err := s.db.ExecContext(ctx, `INSERT INTO vault_registrations (user_id, expires_at) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET expires_at = excluded.expires_at`, userID, exp.UnixMilli())
	return exp.UTC(), err
}

// SignOutDevice signs an app out of the vault: its refresh token stops
// working, and its access token at the next request.
func (s *Service) SignOutDevice(ctx context.Context, userID, deviceID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM vault_devices WHERE id = ? AND user_id = ?`, deviceID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDeviceNotFound
	}
	s.signOutApps(userID, deviceID)
	return nil
}

// checkMasterPassword verifies the master password hash the browser
// derived, with the same limits as signing in to an app.
func (s *Service) checkMasterPassword(ctx context.Context, userID, hash string) (*account, error) {
	a, err := s.accountByUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoVault
	}
	if err != nil {
		return nil, err
	}
	if !s.loginByAccount.allow(a.Email) {
		return nil, errTooManyAttempts
	}
	ok, _, err := auth.VerifyPassword(hash, a.PasswordHash)
	if err != nil || !ok {
		s.log.Info("vault: wrong master password in the web app", "user", userID)
		return nil, ErrWrongMasterPassword
	}
	s.loginByAccount.reset(a.Email)
	return a, nil
}

// UnlockKey returns the user key, wrapped by the master key, once the
// browser proves it knows the master password. The browser unwraps it
// itself; the server never sees the key.
func (s *Service) UnlockKey(ctx context.Context, userID, hash string) (string, error) {
	a, err := s.checkMasterPassword(ctx, userID, hash)
	if err != nil {
		return "", err
	}
	return a.UserKey, nil
}

// MasterPasswordChange is a new master password, prepared in the browser:
// its hash and the same user key wrapped by the new master key. The KDF
// settings stay as they are.
type MasterPasswordChange struct {
	CurrentHash string
	NewHash     string
	UserKey     string
	Hint        string
}

// ChangeMasterPassword replaces the master password. Nothing in the vault
// is re-encrypted (the user key stays the same); every app is signed out,
// as the apps expect, and signs in again with the new password.
func (s *Service) ChangeMasterPassword(ctx context.Context, userID string, c MasterPasswordChange) error {
	if !wrappedUserKey(c.UserKey) || !masterHash(c.NewHash) {
		return ErrInvalidVaultKey
	}
	a, err := s.checkMasterPassword(ctx, userID, c.CurrentHash)
	if err != nil {
		return err
	}
	pwHash, err := auth.HashPassword(c.NewHash)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE vault_accounts SET password_hash = ?, user_key = ?, password_hint = ?,
		security_stamp = ?, revision_ms = ?, updated_at = ? WHERE user_id = ?`,
		pwHash, c.UserKey, clip(strings.TrimSpace(c.Hint), 200), newStamp(), now, now, a.UserID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_devices WHERE user_id = ?`, a.UserID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.signOutApps(a.UserID, "")
	s.log.Info("vault: master password changed", "user", a.UserID)
	return nil
}

// wrappedUserKey checks the shape of a 64-byte key encrypted with
// AES-256-CBC + HMAC-SHA256 (type 2): a 16-byte IV, 80 bytes of ciphertext
// and a 32-byte MAC. The server can't check the key itself.
func wrappedUserKey(s string) bool {
	rest, ok := strings.CutPrefix(s, "2.")
	parts := strings.Split(rest, "|")
	if !ok || len(parts) != 3 {
		return false
	}
	for i, want := range []int{16, 80, 32} {
		b, err := base64.StdEncoding.DecodeString(parts[i])
		if err != nil || len(b) != want {
			return false
		}
	}
	return true
}

// masterHash checks the shape of a master password hash: 32 bytes, base64.
func masterHash(s string) bool {
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) == 32
}
