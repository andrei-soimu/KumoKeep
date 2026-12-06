package auth

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/db"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// Passkeys (WebAuthn): a second step after the password, or a sign-in on
// their own, since the device checks a PIN or fingerprint. The relying
// party is the base URL's host; the user handle is the user's ID.

const (
	passkeyTTL     = 5 * time.Minute
	maxPasskeys    = 20
	maxPasskeyName = 64
)

var (
	ErrPasskeyFailed       = apperr.New("passkey_failed", "the passkey wasn't accepted")
	ErrPasskeysUnavailable = apperr.New("bad_request", "passkeys aren't set up on this server")
	ErrTooManyPasskeys     = &FieldError{Code: "too_many_passkeys", Params: map[string]any{"max": maxPasskeys},
		Msg: "at most 20 passkeys"}
	ErrInvalidPasskeyName = &FieldError{Code: "invalid_passkey_name", Field: "name",
		Params: map[string]any{"max": maxPasskeyName}, Msg: "passkey names are 1-64 characters"}
)

// Passkey is a passkey as the Security page lists it.
type Passkey struct {
	ID         string
	Name       string
	Synced     bool // backed up by a password manager or the platform
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// SetRelyingParty enables passkeys for the web app at base. Development
// adds other origins (the Vite dev server).
func (s *Service) SetRelyingParty(base *url.URL, extraOrigins ...string) error {
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          base.Hostname(),
		RPDisplayName: "KumoKeep",
		RPOrigins:     append([]string{base.Scheme + "://" + base.Host}, extraOrigins...),
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTTL},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTTL},
		},
	})
	if err != nil {
		return err
	}
	s.wa = wa
	return nil
}

// waUser is a user as the WebAuthn library sees them.
type waUser struct {
	u     store.User
	creds []webauthn.Credential
}

func (w *waUser) WebAuthnID() []byte                         { return []byte(w.u.ID) }
func (w *waUser) WebAuthnName() string                       { return w.u.Username }
func (w *waUser) WebAuthnDisplayName() string                { return w.u.Username }
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func (s *Service) waUser(ctx context.Context, userID string) (*waUser, error) {
	u, err := s.q.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT credential FROM passkeys WHERE user_id = ? ORDER BY created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	w := &waUser{u: u}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		w.creds = append(w.creds, c)
	}
	return w, rows.Err()
}

func (w *waUser) descriptors() []protocol.CredentialDescriptor {
	d := make([]protocol.CredentialDescriptor, len(w.creds))
	for i := range w.creds {
		d[i] = w.creds[i].Descriptor()
	}
	return d
}

// Passkeys lists the user's passkeys, oldest first.
func (s *Service) Passkeys(ctx context.Context, userID string) ([]Passkey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, credential, created_at, last_used_at FROM passkeys
		WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var p Passkey
		var raw string
		var created int64
		var used sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &raw, &created, &used); err != nil {
			return nil, err
		}
		var c webauthn.Credential
		if json.Unmarshal([]byte(raw), &c) == nil {
			p.Synced = c.Flags.BackupEligible
		}
		p.CreatedAt = time.Unix(created, 0).UTC()
		if used.Valid {
			t := time.Unix(used.Int64, 0).UTC()
			p.LastUsedAt = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// BeginPasskeyLogin starts a passkey sign-in. With the token of a pending
// sign-in, it's that account's second step; without, any passkey of this
// site may answer (the browser offers them), and the token is new.
func (s *Service) BeginPasskeyLogin(ctx context.Context, token string) (string, *protocol.CredentialAssertion, error) {
	if s.wa == nil {
		return "", nil, ErrPasskeysUnavailable
	}
	if token == "" {
		assertion, sess, err := s.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			return "", nil, err
		}
		raw, err := json.Marshal(sess)
		if err != nil {
			return "", nil, err
		}
		token, _, err := s.newChallenge(ctx, "", "passkey_login", passkeyTTL, raw)
		return token, assertion, err
	}
	c, err := s.challenge(ctx, token, "second_step")
	if err != nil {
		return "", nil, err
	}
	w, err := s.waUser(ctx, c.userID.String)
	if err != nil {
		return "", nil, err
	}
	if len(w.creds) == 0 {
		return "", nil, ErrPasskeyFailed
	}
	assertion, sess, err := s.wa.BeginLogin(w, webauthn.WithUserVerification(protocol.VerificationPreferred))
	if err != nil {
		return "", nil, err
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return "", nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE login_challenges SET webauthn = ? WHERE token_hash = ?`, string(raw), c.hash); err != nil {
		return "", nil, err
	}
	return token, assertion, nil
}

// FinishPasskeyLogin checks the browser's answer (the credential as JSON)
// and creates the session.
func (s *Service) FinishPasskeyLogin(ctx context.Context, token string, response []byte, meta ClientMeta) (string, store.User, error) {
	if s.wa == nil {
		return "", store.User{}, ErrPasskeysUnavailable
	}
	c, err := s.challenge(ctx, token, "second_step", "passkey_login")
	if err != nil {
		return "", store.User{}, err
	}
	if c.userID.Valid && s.fails.blocked("step:"+c.userID.String, s.now()) {
		return "", store.User{}, ErrTooManyAttempts
	}
	var sess webauthn.SessionData
	if !c.webauthn.Valid || json.Unmarshal([]byte(c.webauthn.String), &sess) != nil {
		return "", store.User{}, ErrLoginExpired
	}
	fail := func(why error) (string, store.User, error) {
		s.log.Info("passkey sign-in refused", "err", why)
		if c.purpose == "passkey_login" {
			s.deleteChallenge(ctx, c) // a new one costs nothing
			s.Audit(ctx, "", "login.passkey_failed", meta, nil)
		} else {
			s.failedStep(ctx, c, MethodPasskey, meta)
		}
		return "", store.User{}, ErrPasskeyFailed
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(response)
	if err != nil {
		return fail(err)
	}
	var w *waUser
	var cred *webauthn.Credential
	if c.userID.Valid {
		if w, err = s.waUser(ctx, c.userID.String); err != nil {
			return "", store.User{}, err
		}
		cred, err = s.wa.ValidateLogin(w, sess, parsed)
	} else {
		var found webauthn.User
		found, cred, err = s.wa.ValidatePasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
			var owner string
			err := s.db.QueryRowContext(ctx, `SELECT user_id FROM passkeys WHERE credential_id = ?`, rawID).Scan(&owner)
			if err != nil {
				return nil, errors.New("unknown passkey")
			}
			if !bytes.Equal(userHandle, []byte(owner)) {
				return nil, errors.New("passkey of another user")
			}
			return s.waUser(ctx, owner)
		}, sess, parsed)
		if err == nil {
			w = found.(*waUser)
		}
	}
	if err != nil {
		return fail(err)
	}
	if cred.Authenticator.CloneWarning {
		s.log.Warn("passkey signature counter went back: possibly cloned", "user", w.u.ID)
		return fail(errors.New("signature counter went back"))
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return "", store.User{}, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE passkeys SET credential = ?, last_used_at = ? WHERE credential_id = ? AND user_id = ?`,
		string(raw), s.now().Unix(), cred.ID, w.u.ID); err != nil {
		return "", store.User{}, err
	}
	return s.finishLogin(ctx, c, w.u.ID, meta, map[string]any{"method": MethodPasskey, "passwordless": !c.userID.Valid})
}

// BeginPasskeyRegistration starts adding a passkey, once the password
// checks out.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, u store.User, password string) (string, *protocol.CredentialCreation, error) {
	if s.wa == nil {
		return "", nil, ErrPasskeysUnavailable
	}
	if err := s.CheckPassword(ctx, u, password); err != nil {
		return "", nil, err
	}
	w, err := s.waUser(ctx, u.ID)
	if err != nil {
		return "", nil, err
	}
	if len(w.creds) >= maxPasskeys {
		return "", nil, ErrTooManyPasskeys
	}
	// Discoverable where the device can, so it also signs in on its own.
	creation, sess, err := s.wa.BeginRegistration(w,
		webauthn.WithExclusions(w.descriptors()),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred))
	if err != nil {
		return "", nil, err
	}
	raw, err := json.Marshal(sess)
	if err != nil {
		return "", nil, err
	}
	token, _, err := s.newChallenge(ctx, u.ID, "passkey_register", passkeyTTL, raw)
	return token, creation, err
}

func normPasskeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxPasskeyName || strings.ContainsAny(name, "\x00\r\n") {
		return "", ErrInvalidPasskeyName
	}
	return name, nil
}

// FinishPasskeyRegistration stores the new passkey. If it's the first
// second step, it returns recovery codes and signs out the account's other
// browsers (keepSession is this one's token).
func (s *Service) FinishPasskeyRegistration(ctx context.Context, userID, token, name string, response []byte,
	keepSession string, meta ClientMeta) (Passkey, []string, error) {
	if s.wa == nil {
		return Passkey{}, nil, ErrPasskeysUnavailable
	}
	name, err := normPasskeyName(name)
	if err != nil {
		return Passkey{}, nil, err
	}
	c, err := s.challenge(ctx, token, "passkey_register")
	if err != nil || c.userID.String != userID {
		return Passkey{}, nil, ErrLoginExpired
	}
	var sess webauthn.SessionData
	if json.Unmarshal([]byte(c.webauthn.String), &sess) != nil {
		return Passkey{}, nil, ErrLoginExpired
	}
	s.deleteChallenge(ctx, c)
	w, err := s.waUser(ctx, userID)
	if err != nil {
		return Passkey{}, nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(response)
	if err != nil {
		s.log.Info("passkey refused", "err", err)
		return Passkey{}, nil, ErrPasskeyFailed
	}
	cred, err := s.wa.CreateCredential(w, sess, parsed)
	if err != nil {
		s.log.Info("passkey refused", "err", err)
		return Passkey{}, nil, ErrPasskeyFailed
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		return Passkey{}, nil, err
	}
	on, err := s.HasTwoStep(ctx, userID)
	if err != nil {
		return Passkey{}, nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Passkey{}, nil, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_id = ?`, userID).Scan(&n); err != nil {
		return Passkey{}, nil, err
	}
	if n >= maxPasskeys {
		return Passkey{}, nil, ErrTooManyPasskeys
	}
	p := Passkey{ID: uuid.NewString(), Name: name, Synced: cred.Flags.BackupEligible, CreatedAt: s.now().UTC().Truncate(time.Second)}
	_, err = tx.ExecContext(ctx, `INSERT INTO passkeys (id, user_id, credential_id, name, credential, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, p.ID, userID, cred.ID, name, string(raw), p.CreatedAt.Unix())
	if db.IsUniqueViolation(err) {
		return Passkey{}, nil, ErrPasskeyFailed // already registered (to anyone)
	}
	if err != nil {
		return Passkey{}, nil, err
	}
	codes, err := s.turnedOn(ctx, tx, userID, HashToken(keepSession), !on)
	if err != nil {
		return Passkey{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return Passkey{}, nil, err
	}
	s.Audit(ctx, userID, "two_step.passkey_added", meta, map[string]any{"name": name})
	return p, codes, nil
}

// RenamePasskey changes a passkey's name.
func (s *Service) RenamePasskey(ctx context.Context, userID, id, name string) error {
	name, err := normPasskeyName(name)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE passkeys SET name = ? WHERE id = ? AND user_id = ?`, name, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apperr.New("not_found", "no such passkey")
	}
	return nil
}

// DeletePasskey removes a passkey (password required).
func (s *Service) DeletePasskey(ctx context.Context, u store.User, id, password string, meta ClientMeta) error {
	if err := s.CheckPassword(ctx, u, password); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	err = tx.QueryRowContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ? RETURNING name`, id, u.ID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.New("not_found", "no such passkey")
	}
	if err != nil {
		return err
	}
	if err := turnedOff(ctx, tx, u.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.Audit(ctx, u.ID, "two_step.passkey_removed", meta, map[string]any{"name": name})
	return nil
}
