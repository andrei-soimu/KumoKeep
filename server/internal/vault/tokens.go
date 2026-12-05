package vault

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Access tokens are JWTs because the apps read their claims (user id, email,
// name, premium). They are signed with a server key (HS256) and checked
// against the account's security stamp and the device, so signing out a
// device or changing the stamp ends them.

type claims struct {
	Nbf        int64    `json:"nbf"`
	Exp        int64    `json:"exp"`
	Iss        string   `json:"iss"`
	Sub        string   `json:"sub"`
	Premium    bool     `json:"premium"`
	Name       string   `json:"name"`
	Email      string   `json:"email"`
	Verified   bool     `json:"email_verified"`
	Stamp      string   `json:"sstamp"`
	Device     string   `json:"device"`
	DeviceType string   `json:"devicetype"`
	ClientID   string   `json:"client_id"`
	Scope      []string `json:"scope"`
	Amr        []string `json:"amr"`
}

var b64 = base64.RawURLEncoding

func (s *Service) sign(c claims) string {
	header := b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, _ := json.Marshal(c)
	unsigned := header + "." + b64.EncodeToString(payload)
	mac := hmac.New(sha256.New, s.jwtKey)
	mac.Write([]byte(unsigned))
	return unsigned + "." + b64.EncodeToString(mac.Sum(nil))
}

// verify checks a token's signature and lifetime.
func (s *Service) verify(token string) (claims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, false
	}
	if h, err := b64.DecodeString(parts[0]); err != nil || string(h) != `{"alg":"HS256","typ":"JWT"}` {
		return claims{}, false
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return claims{}, false
	}
	mac := hmac.New(sha256.New, s.jwtKey)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return claims{}, false
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return claims{}, false
	}
	var c claims
	if json.Unmarshal(payload, &c) != nil {
		return claims{}, false
	}
	now := s.now().Unix()
	if now < c.Nbf-60 || now >= c.Exp {
		return claims{}, false
	}
	return c, true
}

func (s *Service) issuer() string { return s.baseURL.String() + Prefix + "/identity" }

func newRefreshToken() (string, []byte) {
	b := make([]byte, 48)
	rand.Read(b)
	t := b64.EncodeToString(b)
	h := sha256.Sum256([]byte(t))
	return t, h[:]
}

type tokens struct {
	Access  string
	Refresh string
	Expires int // seconds
}

func (s *Service) accessToken(a *account, d device, clientID string) tokens {
	now := s.now()
	return tokens{
		Access: s.sign(claims{
			Nbf: now.Unix(), Exp: now.Add(accessTokenTTL).Unix(), Iss: s.issuer(), Sub: a.UserID,
			Premium: true, Name: a.Name, Email: a.Email, Verified: true, Stamp: a.SecurityStamp,
			Device: d.ID, DeviceType: deviceTypeName(d.Type), ClientID: clientID,
			Scope: []string{"api", "offline_access"}, Amr: []string{"Application"},
		}),
		Expires: int(accessTokenTTL.Seconds()),
	}
}

// deviceTypeName names the clients' device type numbers, for the token.
func deviceTypeName(t int) string {
	names := map[int]string{0: "Android", 1: "iOS", 2: "ChromeExtension", 3: "FirefoxExtension", 4: "OperaExtension",
		5: "EdgeExtension", 6: "WindowsDesktop", 7: "MacOsDesktop", 8: "LinuxDesktop", 9: "ChromeBrowser",
		10: "FirefoxBrowser", 11: "OperaBrowser", 12: "EdgeBrowser", 13: "IEBrowser", 14: "UnknownBrowser",
		15: "AndroidAmazon", 16: "UWP", 17: "SafariBrowser", 18: "VivaldiBrowser", 19: "VivaldiExtension",
		20: "SafariExtension", 21: "SDK", 22: "Server", 23: "WindowsCLI", 24: "MacOsCLI", 25: "LinuxCLI"}
	if n, ok := names[t]; ok {
		return n
	}
	return "Unknown"
}

type authed struct {
	Account *account
	Device  device
}

// authenticate checks the bearer token (see checkToken).
func (s *Service) authenticate(next func(http.ResponseWriter, *http.Request, authed)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			s.fail(w, r, errUnauthorized)
			return
		}
		au, err := s.checkToken(r.Context(), strings.TrimSpace(token))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next(w, r, au)
	}
}

// checkToken checks an access token: signature, lifetime, that the device
// is still signed in and the security stamp unchanged.
func (s *Service) checkToken(ctx context.Context, token string) (authed, error) {
	c, ok := s.verify(token)
	if !ok {
		return authed{}, errUnauthorized
	}
	a, err := s.accountByUser(ctx, c.Sub)
	if err != nil || a.SecurityStamp != c.Stamp {
		return authed{}, errUnauthorized
	}
	d, err := s.deviceByID(ctx, a.UserID, c.Device)
	if err != nil || d.ExpiresAt < s.now().UnixMilli() {
		return authed{}, errUnauthorized
	}
	return authed{Account: a, Device: d}, nil
}

type device struct {
	ID         string
	UserID     string
	Identifier string
	Type       int
	Name       string
	ExpiresAt  int64 // ms
	CreatedAt  int64 // ms
	LastSeenAt int64 // ms
}

func scanDevice(row interface{ Scan(...any) error }) (device, error) {
	var d device
	err := row.Scan(&d.ID, &d.UserID, &d.Identifier, &d.Type, &d.Name, &d.ExpiresAt, &d.CreatedAt, &d.LastSeenAt)
	return d, err
}

const deviceColumns = `id, user_id, identifier, type, name, expires_at, created_at, last_seen_at`

func (s *Service) deviceByID(ctx context.Context, userID, id string) (device, error) {
	return scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM vault_devices WHERE id = ? AND user_id = ?`, id, userID))
}

// signIn records (or refreshes) a device and gives it a new refresh token.
func (s *Service) signIn(ctx context.Context, a *account, identifier, name string, typ int) (device, string, error) {
	now := s.now().UnixMilli()
	refresh, hash := newRefreshToken()
	expires := s.now().Add(refreshTokenTTL).UnixMilli()
	if identifier == "" {
		identifier = newID()
	}
	name = clip(strings.TrimSpace(name), 100)
	if name == "" {
		name = deviceTypeName(typ)
	}
	d, err := scanDevice(s.db.QueryRowContext(ctx, `
		INSERT INTO vault_devices (id, user_id, identifier, type, name, refresh_hash, expires_at, created_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, identifier) DO UPDATE SET type = excluded.type, name = excluded.name,
			refresh_hash = excluded.refresh_hash, expires_at = excluded.expires_at, last_seen_at = excluded.last_seen_at
		RETURNING `+deviceColumns,
		newID(), a.UserID, clip(identifier, 100), typ, name, hash, expires, now, now))
	return d, refresh, err
}

var errBadRefresh = &apiError{status: http.StatusBadRequest, message: "Please sign in again.", grant: "invalid_grant"}

// refresh trades a refresh token for an access token. Refresh tokens are
// kept (the apps share one between processes) and their expiry slides.
func (s *Service) refresh(ctx context.Context, token string) (*account, device, error) {
	h := sha256.Sum256([]byte(token))
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM vault_devices WHERE refresh_hash = ?`, h[:]))
	if errors.Is(err, sql.ErrNoRows) || (err == nil && d.ExpiresAt < s.now().UnixMilli()) {
		return nil, device{}, errBadRefresh
	}
	if err != nil {
		return nil, device{}, err
	}
	a, err := s.accountByUser(ctx, d.UserID)
	if err != nil {
		return nil, device{}, errBadRefresh
	}
	now := s.now()
	d.ExpiresAt, d.LastSeenAt = now.Add(refreshTokenTTL).UnixMilli(), now.UnixMilli()
	_, err = s.db.ExecContext(ctx, `UPDATE vault_devices SET expires_at = ?, last_seen_at = ? WHERE id = ?`, d.ExpiresAt, d.LastSeenAt, d.ID)
	return a, d, err
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
