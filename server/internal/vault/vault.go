// Package vault is KumoKeep's password manager: a server for the Bitwarden
// client protocol, so the official open-source Bitwarden apps (mobile,
// desktop, browser extensions, CLI) can use it. It is mounted at /vault; in
// an app, the self-hosted server URL is https://<host>/vault.
//
// The vault is end-to-end encrypted: apps derive keys from the master
// password and encrypt everything before upload. The server keeps only
// ciphertext and an Argon2id hash of the client's master password hash.
// The master password is separate from the KumoKeep login, and only an
// existing KumoKeep user can create a vault account, in a window they open
// from the web app.
//
// There is no published spec for third-party servers. Shapes follow what the
// official clients send and expect, as observed and as documented by the
// Vaultwarden project; nothing is copied from either. See
// docs/ARCHITECTURE.md#password-manager for what is supported.
package vault

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// Prefix is where the vault is mounted.
	Prefix = "/vault"
	// RegistrationWindow is how long a KumoKeep user has to create their
	// vault account in an app after allowing it in the web app.
	RegistrationWindow = time.Hour

	accessTokenTTL  = time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour
	maxBody         = 2 << 20 // one request; imports are bigger
	maxImportBody   = 50 << 20
	maxCipherData   = 512 << 10 // one item's encrypted fields
)

type Service struct {
	db      *sql.DB
	log     *slog.Logger
	baseURL *url.URL
	now     func() time.Time

	attachDir string // <data>/vault/attachments

	jwtKey []byte
	hub    *hub // live notifications

	// ClientIP returns the client's address (set by the HTTP server, which
	// knows whether to trust a proxy).
	ClientIP func(*http.Request) string

	loginByIP      *limiter
	loginByAccount *limiter
	unauthByIP     *limiter
}

// NewService loads (or creates) the token signing key. Attachments are
// kept under dataDir/vault/attachments.
func NewService(ctx context.Context, db *sql.DB, baseURL *url.URL, dataDir string, log *slog.Logger) (*Service, error) {
	s := &Service{
		db: db, log: log, baseURL: baseURL, now: time.Now, hub: newHub(),
		attachDir:      filepath.Join(dataDir, "vault", "attachments"),
		ClientIP:       func(r *http.Request) string { return r.RemoteAddr },
		loginByIP:      newLimiter(20, 15*time.Minute),
		loginByAccount: newLimiter(10, 15*time.Minute),
		unauthByIP:     newLimiter(60, 15*time.Minute),
	}
	err := db.QueryRowContext(ctx, `SELECT value FROM vault_secrets WHERE name = 'jwt'`).Scan(&s.jwtKey)
	if errors.Is(err, sql.ErrNoRows) {
		key := make([]byte, 32)
		rand.Read(key)
		if _, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO vault_secrets (name, value) VALUES ('jwt', ?)`, key); err != nil {
			return nil, err
		}
		err = db.QueryRowContext(ctx, `SELECT value FROM vault_secrets WHERE name = 'jwt'`).Scan(&s.jwtKey)
	}
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.attachDir, 0o700); err != nil {
		return nil, err
	}
	return s, nil
}

// apiError is an error the clients show: a message in their error format.
type apiError struct {
	status  int
	message string
	grant   string // "invalid_grant" for token errors the clients treat as signed out
	extra   map[string]any
}

func (e *apiError) Error() string { return e.message }

func badRequest(msg string) error { return &apiError{status: http.StatusBadRequest, message: msg} }

var (
	errNotFound     = &apiError{status: http.StatusNotFound, message: "Not found."}
	errUnauthorized = &apiError{status: http.StatusUnauthorized, message: "Unauthorized."}
	errRateLimited  = &apiError{status: http.StatusTooManyRequests, message: "Too many attempts. Try again later."}
	errTooLarge     = &apiError{status: http.StatusRequestEntityTooLarge, message: "The request is too large."}
)

// writeJSON writes v with the headers every vault response has.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// fail writes an error in the shape the clients parse: they show
// message / errorModel.message, and treat error=invalid_grant on the token
// endpoint as "sign in again".
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *apiError
	if !errors.As(err, &e) {
		s.log.Error("vault: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		e = &apiError{status: http.StatusInternalServerError, message: "Something went wrong on the server."}
	}
	body := map[string]any{
		"message":          e.message,
		"validationErrors": map[string][]string{"": {e.message}},
		"errorModel":       map[string]any{"message": e.message, "object": "error"},
		"ErrorModel":       map[string]any{"Message": e.message, "Object": "error"},
		"object":           "error",
	}
	if e.grant != "" {
		body["error"] = e.grant
		body["error_description"] = e.message
	}
	for k, v := range e.extra {
		body[k] = v
	}
	writeJSON(w, e.status, body)
}

// decode reads a JSON body of at most limit bytes into v.
func decode(r *http.Request, limit int64, v any) error {
	body := http.MaxBytesReader(nil, r.Body, limit)
	dec := json.NewDecoder(body)
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return errTooLarge
		}
		return badRequest("The request body isn't valid JSON.")
	}
	return nil
}

// date formats a time like the clients expect.
func date(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000000Z")
}

// extensionOrigin reports whether an Origin is a browser extension's: they
// call the vault cross-origin with bearer tokens.
func extensionOrigin(origin string) bool {
	for _, p := range []string{"chrome-extension://", "moz-extension://", "safari-web-extension://", "ms-browser-extension://"} {
		if strings.HasPrefix(origin, p) {
			return true
		}
	}
	return false
}

// cors answers preflights and allows browser extensions. Nothing here uses
// cookies, so no credentials are allowed.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); extensionOrigin(o) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
				h.Set("Access-Control-Max-Age", "3600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// limiter counts attempts per key in a fixed window.
type limiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string]*hit
}

type hit struct {
	n     int
	start time.Time
}

func newLimiter(limit int, window time.Duration) *limiter {
	return &limiter{limit: limit, window: window, hits: map[string]*hit{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.hits) > 10000 {
		for k, h := range l.hits {
			if now.Sub(h.start) > l.window {
				delete(l.hits, k)
			}
		}
	}
	h := l.hits[key]
	if h == nil || now.Sub(h.start) > l.window {
		h = &hit{start: now}
		l.hits[key] = h
	}
	h.n++
	return h.n <= l.limit
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}
