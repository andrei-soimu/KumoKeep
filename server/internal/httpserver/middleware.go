package httpserver

import (
	"errors"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/config"
)

// securityHeaders sets headers common to every response. The CSP is set per
// handler group: strict for the API (apiHeaders), and for the web app by the
// web package, because SvelteKit carries its script hashes in a <meta> CSP.
func securityHeaders(cfg *config.Config) func(http.Handler) http.Handler {
	hsts := cfg.SecureCookies()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "same-origin")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")
			h.Set("Cross-Origin-Resource-Policy", "same-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
			if hsts {
				h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}

func apiHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// authenticate resolves the request's credentials: a device bearer token
// (Authorization: Bearer kka_...) or the browser session cookie. ok is false
// if the response has been written.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, isBearer := strings.CutPrefix(h, "Bearer ")
		if !isBearer {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "use a Bearer token")
			return nil, false
		}
		u, d, err := s.auth.AuthenticateDevice(r.Context(), strings.TrimSpace(tok), s.clientIP(r))
		if errors.Is(err, auth.ErrUnauthenticated) {
			// RFC 6750: tells the client to refresh its access token.
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, "unauthenticated", "invalid or expired access token")
			return nil, false
		}
		if err != nil {
			s.internalError(w, r, err)
			return nil, false
		}
		ctx := auth.WithDevice(auth.WithUser(r.Context(), u, ""), d)
		return r.WithContext(ctx), true
	}

	c, err := r.Cookie(s.cfg.SessionCookieName())
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "login required")
		return nil, false
	}
	u, err := s.auth.Authenticate(r.Context(), c.Value)
	if errors.Is(err, auth.ErrUnauthenticated) {
		s.clearSessionCookie(w)
		writeError(w, http.StatusUnauthorized, "unauthenticated", "login required")
		return nil, false
	}
	if err != nil {
		s.internalError(w, r, err)
		return nil, false
	}
	return r.WithContext(auth.WithUser(r.Context(), u, c.Value)), true
}

// requireUser accepts a browser session or any device.
func (s *Server) requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r, ok := s.authenticate(w, r); ok {
			next(w, r)
		}
	})
}

// requireScope accepts a browser session, or a device granted scope.
func (s *Server) requireScope(scope string, next http.HandlerFunc) http.Handler {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if d, isDevice := auth.DeviceFrom(r.Context()); isDevice && !auth.HasScope(d, scope) {
			s.fail(w, r, auth.ErrInsufficientScope.With(map[string]any{"scope": scope}))
			return
		}
		next(w, r)
	})
}

// requireSession accepts only a browser session: account administration and
// device management can't be done with a device token, so a stolen token
// can't approve new devices or revoke the others.
func (s *Server) requireSession(next http.HandlerFunc) http.Handler {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if _, isDevice := auth.DeviceFrom(r.Context()); isDevice {
			s.fail(w, r, auth.ErrInsufficientScope)
			return
		}
		next(w, r)
	})
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.Handler {
	return s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		if u, _ := auth.UserFrom(r.Context()); u.Role != auth.RoleAdmin {
			writeError(w, http.StatusForbidden, "forbidden", "admin only")
			return
		}
		next(w, r)
	})
}

func (s *Server) clientMeta(r *http.Request) auth.ClientMeta {
	return auth.ClientMeta{IP: s.clientIP(r), UserAgent: r.UserAgent()}
}

// clientIP returns the client address. With TrustProxy it uses the rightmost
// X-Forwarded-For entry, i.e. the one appended by our own reverse proxy;
// entries further left are client-controlled and can't be trusted.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status == http.StatusOK && r.URL.Path == "/api/v1/health" {
			return // container health checks, every 30 s
		}
		// Never log query strings or share tokens: both can grant access.
		s.log.Info("request", "method", r.Method, "path", redactPath(r.URL.Path), "status", rec.status,
			"dur_ms", time.Since(start).Milliseconds(), "ip", s.clientIP(r))
	})
}

func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic", "err", v, "path", r.URL.Path, "stack", string(debug.Stack()))
				writeError(w, http.StatusInternalServerError, "internal", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// redactPath hides share link tokens in logs: /s/<token> and
// /api/v1/public/shares/<token>/... are logged with the token masked.
func redactPath(p string) string {
	for _, prefix := range []string{"/s/", "/api/v1/public/shares/"} {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			_, tail, _ := strings.Cut(rest, "/")
			if tail != "" {
				tail = "/" + tail
			}
			return prefix + "…" + tail
		}
	}
	return p
}

// noIndex keeps search engines away from public share pages.
func noIndex(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		next.ServeHTTP(w, r)
	})
}
