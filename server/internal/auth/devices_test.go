package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

func pkce() (verifier, challenge string) {
	verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk" // RFC 7636 appendix B
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestRFC7636Example(t *testing.T) {
	if _, c := pkce(); c != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %s does not match RFC 7636 appendix B", c)
	}
}

func approvedDevice(t *testing.T, s *Service) (Tokens, string) {
	t.Helper()
	ctx := context.Background()
	u, err := s.CreateUser(ctx, NewUser{Username: "dev", Email: "dev@example.com", Password: "a very good password", Role: RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	v, c := pkce()
	req := AuthorizeRequest{DeviceName: "pc", DeviceKind: "desktop", Scopes: []string{"files"},
		RedirectURI: "http://127.0.0.1:5000/cb", CodeChallenge: c, CodeChallengeMethod: "S256"}
	code, err := s.Authorize(ctx, u, req, meta)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.ExchangeCode(ctx, code, v, req.RedirectURI, meta)
	if err != nil {
		t.Fatal(err)
	}
	return tok, u.ID
}

func TestAccessTokenExpires(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	tok, _ := approvedDevice(t, s)
	if _, _, err := s.AuthenticateDevice(ctx, tok.AccessToken, "ip"); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Now().Add(AccessTokenTTL + time.Second) }
	if _, _, err := s.AuthenticateDevice(ctx, tok.AccessToken, "ip"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired access token: %v", err)
	}
	// The refresh token still works and issues a fresh access token.
	t2, _, err := s.Refresh(ctx, tok.RefreshToken, meta)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateDevice(ctx, t2.AccessToken, "ip"); err != nil {
		t.Fatalf("new access token: %v", err)
	}
	// Refresh and access tokens aren't interchangeable.
	if _, _, err := s.AuthenticateDevice(ctx, t2.RefreshToken, "ip"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatal("refresh token accepted as access token")
	}
	if _, _, err := s.Refresh(ctx, t2.AccessToken, meta); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("access token accepted as refresh token")
	}
}

func TestAuthCodeExpires(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, NewUser{Username: "dev", Email: "dev@example.com", Password: "a very good password", Role: RoleUser})
	v, c := pkce()
	req := AuthorizeRequest{DeviceName: "pc", DeviceKind: "desktop", Scopes: []string{"files"},
		RedirectURI: "http://127.0.0.1:5000/cb", CodeChallenge: c, CodeChallengeMethod: "S256"}
	code, err := s.Authorize(ctx, u, req, meta)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Now().Add(AuthCodeTTL + time.Second) }
	if _, _, err := s.ExchangeCode(ctx, code, v, req.RedirectURI, meta); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("expired code: %v", err)
	}
	if n, err := s.CleanupExpiredDeviceTokens(ctx); err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
}

func TestDisabledUserDeviceIsRejected(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	tok, uid := approvedDevice(t, s)
	if _, err := s.db.Exec(`UPDATE users SET disabled_at = 1 WHERE id = ?`, uid); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateDevice(ctx, tok.AccessToken, "ip"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled user's device: %v", err)
	}
	if _, _, err := s.Refresh(ctx, tok.RefreshToken, meta); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("disabled user's device refreshed: %v", err)
	}
}
