package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// App sign-in (docs/ARCHITECTURE.md#app-sign-in): the mobile app signs in
// with the username or email and password typed into it, plus an
// authenticator or recovery code when two-step sign-in is on, and gets
// device tokens like an app approved in the browser. Same password checks,
// limits and audit events as the web sign-in. Passkeys need the browser.

// DeviceSignIn is the device an app sign-in creates.
type DeviceSignIn struct {
	Name string
	Kind string // "mobile" or "cli"
}

// appScopes are what an app signed in with a password may do. Vault
// backups need the browser, where the permission is a separate choice.
const appScopes = ScopeFiles

func (d DeviceSignIn) normalize() (DeviceSignIn, error) {
	name, err := normalizeDeviceName(d.Name)
	if err != nil {
		return d, err
	}
	if d.Kind != "mobile" && d.Kind != "cli" {
		return d, ErrInvalidDeviceKind
	}
	return DeviceSignIn{Name: name, Kind: d.Kind}, nil
}

// DeviceLogin checks the password and creates the device. For accounts
// with two-step sign-in it returns *SecondStepRequired; finish with
// FinishDeviceSecondStep.
func (s *Service) DeviceLogin(ctx context.Context, login, password string, dev DeviceSignIn, meta ClientMeta) (Tokens, store.Device, error) {
	dev, err := dev.normalize()
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	u, err := s.checkLogin(ctx, login, password, meta)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	methods, err := s.Methods(ctx, u.ID)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	if len(methods) > 0 {
		raw, err := json.Marshal(dev)
		if err != nil {
			return Tokens{}, store.Device{}, err
		}
		token, exp, err := s.newChallenge(ctx, u.ID, "device_second_step", secondStepTTL, nil)
		if err != nil {
			return Tokens{}, store.Device{}, err
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE login_challenges SET device = ? WHERE token_hash = ?`,
			string(raw), HashToken(token)); err != nil {
			return Tokens{}, store.Device{}, err
		}
		s.Audit(ctx, u.ID, "login.password_ok", meta, map[string]any{"device": dev.Name})
		// The app can't answer a passkey.
		methods = slices.DeleteFunc(methods, func(m string) bool { return m == MethodPasskey })
		return Tokens{}, store.Device{}, &SecondStepRequired{Token: token, Methods: methods, ExpiresAt: exp.UTC()}
	}
	return s.finishDeviceLogin(ctx, u, dev, meta, nil)
}

// FinishDeviceSecondStep checks an authenticator or recovery code for a
// pending app sign-in and creates the device.
func (s *Service) FinishDeviceSecondStep(ctx context.Context, token, method, code string, meta ClientMeta) (Tokens, store.Device, error) {
	c, detail, err := s.checkSecondStep(ctx, token, "device_second_step", method, code, meta)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	s.deleteChallenge(ctx, c)
	var dev DeviceSignIn
	if err := json.Unmarshal([]byte(c.device.String), &dev); err != nil {
		return Tokens{}, store.Device{}, ErrLoginExpired
	}
	u, err := s.q.GetUserByID(ctx, c.userID.String)
	if errors.Is(err, sql.ErrNoRows) {
		return Tokens{}, store.Device{}, ErrLoginExpired
	}
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	if u.DisabledAt.Valid {
		return Tokens{}, store.Device{}, ErrInvalidCredentials
	}
	return s.finishDeviceLogin(ctx, u, dev, meta, detail)
}

func (s *Service) finishDeviceLogin(ctx context.Context, u store.User, dev DeviceSignIn, meta ClientMeta, detail map[string]any) (Tokens, store.Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	defer tx.Rollback()
	t, d, err := s.addDevice(ctx, s.q.WithTx(tx), u.ID, dev.Name, dev.Kind, appScopes, meta)
	if err != nil {
		return Tokens{}, store.Device{}, err
	}
	if err := tx.Commit(); err != nil {
		return Tokens{}, store.Device{}, err
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["device"] = d.Name
	s.Audit(ctx, u.ID, "login.success", meta, detail)
	s.Audit(ctx, u.ID, "device.added", meta, map[string]any{"device": d.ID, "name": d.Name})
	return t, d, nil
}
