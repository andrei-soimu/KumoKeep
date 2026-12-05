package vault

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// For the KumoKeep web app (cookie sessions, under /api/v1/vault): the
// vault's status, allowing account creation, and signing out apps.

var ErrDeviceNotFound = apperr.New("not_found", "no such vault device")

type Status struct {
	Enabled          bool
	Email            string
	CreatedAt        time.Time
	Items            int
	Folders          int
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
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM vault_ciphers WHERE user_id = ? AND deleted_ms IS NULL),
		(SELECT count(*) FROM vault_folders WHERE user_id = ?)`, userID, userID).Scan(&st.Items, &st.Folders); err != nil {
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
	return nil
}
