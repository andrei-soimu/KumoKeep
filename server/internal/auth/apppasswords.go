package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// App passwords let WebDAV clients (file managers, rclone, phone apps) sign in
// with HTTP Basic auth. Each client gets its own, revocable password; none of
// them work for the web app or the API, and the account password is never
// stored in a third-party app.

const (
	appPasswordPrefix   = "kkp_"
	MaxAppPasswordName  = 64
	MaxAppPasswords     = 50
	appPasswordTouchGap = time.Hour
)

var (
	ErrInvalidAppPasswordName = &FieldError{Code: "invalid_app_password_name", Field: "name",
		Params: map[string]any{"max": MaxAppPasswordName}, Msg: "name must be 1-64 characters"}
	ErrTooManyAppPasswords = apperr.New("too_many_app_passwords", "too many app passwords; revoke unused ones first").
				With(map[string]any{"max": MaxAppPasswords})
	ErrAppPasswordNotFound = apperr.New("not_found", "no such app password")
)

// lowercase base32 without padding: easy to read and type, 160 bits.
var appPasswordEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newAppPassword() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return appPasswordPrefix + strings.ToLower(appPasswordEncoding.EncodeToString(b)), nil
}

// CreateAppPassword creates an app password. The plain password is returned
// only here: the server keeps only its hash.
func (s *Service) CreateAppPassword(ctx context.Context, user store.User, name string, meta ClientMeta) (store.AppPassword, string, error) {
	name, err := normalizeDeviceName(name)
	if err != nil {
		return store.AppPassword{}, "", ErrInvalidAppPasswordName
	}
	if n, err := s.q.CountAppPasswords(ctx, user.ID); err != nil {
		return store.AppPassword{}, "", err
	} else if n >= MaxAppPasswords {
		return store.AppPassword{}, "", ErrTooManyAppPasswords
	}
	pw, err := newAppPassword()
	if err != nil {
		return store.AppPassword{}, "", err
	}
	ap, err := s.q.CreateAppPassword(ctx, store.CreateAppPasswordParams{
		ID: uuid.NewString(), UserID: user.ID, Name: name, TokenHash: HashToken(pw), CreatedAt: s.now().Unix(),
	})
	if err != nil {
		return store.AppPassword{}, "", err
	}
	s.Audit(ctx, user.ID, "app_password.created", meta, map[string]any{"id": ap.ID, "name": name})
	return ap, pw, nil
}

func (s *Service) ListAppPasswords(ctx context.Context, userID string) ([]store.AppPassword, error) {
	return s.q.ListAppPasswords(ctx, userID)
}

func (s *Service) RevokeAppPassword(ctx context.Context, userID, id string, meta ClientMeta) error {
	n, err := s.q.RevokeAppPassword(ctx, store.RevokeAppPasswordParams{
		RevokedAt: sql.NullInt64{Int64: s.now().Unix(), Valid: true}, ID: id, UserID: userID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrAppPasswordNotFound
	}
	s.Audit(ctx, userID, "app_password.revoked", meta, map[string]any{"id": id})
	return nil
}

// AuthenticateAppPassword checks HTTP Basic credentials: the login (username
// or email) must belong to the app password's owner.
func (s *Service) AuthenticateAppPassword(ctx context.Context, login, password, ip string) (store.User, error) {
	if !strings.HasPrefix(password, appPasswordPrefix) {
		return store.User{}, ErrUnauthenticated
	}
	row, err := s.q.GetAppPasswordWithUser(ctx, HashToken(password))
	if errors.Is(err, sql.ErrNoRows) {
		return store.User{}, ErrUnauthenticated
	}
	if err != nil {
		return store.User{}, err
	}
	u := row.User
	login = strings.TrimSpace(login)
	if u.DisabledAt.Valid || !(strings.EqualFold(login, u.Username) || strings.EqualFold(login, u.Email)) {
		return store.User{}, ErrUnauthenticated
	}
	now := s.now()
	if ap := row.AppPassword; !ap.LastUsedAt.Valid || now.Unix()-ap.LastUsedAt.Int64 >= int64(appPasswordTouchGap/time.Second) {
		if err := s.q.TouchAppPassword(ctx, store.TouchAppPasswordParams{
			LastUsedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, LastIP: ip, ID: ap.ID,
		}); err != nil {
			s.log.Warn("touch app password failed", "err", err)
		}
	}
	return u, nil
}
