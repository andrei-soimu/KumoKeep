package httpserver

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/dav"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// WebDAV at /dav/ for file managers, rclone and phone apps. Authentication is
// HTTP Basic with the KumoKeep username (or email) and an app password; the
// account password and session cookies are not accepted here.

const davPrefix = "/dav"

type davLocks struct {
	mu    sync.Mutex
	users map[string]webdav.LockSystem
}

// forUser gives each user their own lock table, so equal paths of different
// users never block each other.
func (l *davLocks) forUser(id string) webdav.LockSystem {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.users == nil {
		l.users = map[string]webdav.LockSystem{}
	}
	ls, ok := l.users[id]
	if !ok {
		ls = webdav.NewMemLS()
		l.users[id] = ls
	}
	return ls
}

func (s *Server) davChallenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="KumoKeep WebDAV", charset="UTF-8"`)
	http.Error(w, "an app password is required (create one under Devices)", http.StatusUnauthorized)
}

func (s *Server) davAuth(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	ip := s.clientIP(r)
	if s.davFailByIP.Blocked(ip) {
		w.Header().Set("Retry-After", strconv.Itoa(int(loginWindow/time.Second)))
		http.Error(w, "too many failed sign-ins", http.StatusTooManyRequests)
		return store.User{}, false
	}
	login, password, ok := r.BasicAuth()
	if !ok {
		s.davChallenge(w)
		return store.User{}, false
	}
	u, err := s.auth.AuthenticateAppPassword(r.Context(), login, password, ip)
	if errors.Is(err, auth.ErrUnauthenticated) {
		s.davFailByIP.Allow(ip) // count the failure
		s.davChallenge(w)
		return store.User{}, false
	}
	if err != nil {
		s.log.Error("webdav auth", "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return store.User{}, false
	}
	return u, true
}

// precheckPut turns size and quota problems into proper statuses before
// x/net/webdav starts (it would report them as 405 after the upload).
func (s *Server) precheckPut(w http.ResponseWriter, r *http.Request, u store.User) bool {
	if r.ContentLength > s.files.MaxUploadBytes {
		http.Error(w, "file too large", http.StatusRequestEntityTooLarge)
		return false
	}
	if r.ContentLength <= 0 {
		return true
	}
	used, quota, err := s.files.Usage(r.Context(), u.ID)
	if err != nil || !quota.Valid {
		return true
	}
	delta := r.ContentLength
	if p, err := stripDAVPrefix(r.URL.Path); err == nil {
		if n, err := s.files.Resolve(r.Context(), u.ID, p); err == nil && !n.IsDir() {
			delta -= n.Size // replacing: only the difference counts
		}
	}
	if used+delta > quota.Int64 {
		http.Error(w, "storage quota exceeded", http.StatusInsufficientStorage)
		return false
	}
	return true
}

func stripDAVPrefix(p string) (string, error) {
	if len(p) < len(davPrefix) || p[:len(davPrefix)] != davPrefix {
		return "", os.ErrNotExist
	}
	return "/" + p[len(davPrefix):], nil
}

func (s *Server) handleDAV(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	// User content must never render on our origin: downloads are
	// attachments and anything served is sandboxed.
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		h.Set("Content-Disposition", "attachment")
	}

	u, ok := s.davAuth(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if r.Method == http.MethodPut {
		if !s.precheckPut(w, r, u) {
			return
		}
		body := &dav.Body{ReadCloser: http.MaxBytesReader(w, r.Body, s.files.MaxUploadBytes), Expected: r.ContentLength}
		r.Body = body
		ctx = dav.WithBody(ctx, body)
	}
	handler := &webdav.Handler{
		Prefix:     davPrefix,
		FileSystem: dav.New(s.files, u.ID),
		LockSystem: s.davLocks.forUser(u.ID),
		Logger: func(r *http.Request, err error) {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				s.log.Debug("webdav", "method", r.Method, "path", r.URL.Path, "err", err)
			}
		},
	}
	handler.ServeHTTP(w, r.WithContext(ctx))
}
