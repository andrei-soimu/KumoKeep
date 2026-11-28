package httpserver

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
	"github.com/andrei-soimu/KumoKeep/server/internal/locale"
)

type userDTO struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Locale    string    `json:"locale"`
	CreatedAt time.Time `json:"created_at"`
}

func toUserDTO(u store.User) userDTO {
	return userDTO{ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role, Locale: u.Locale,
		CreatedAt: time.Unix(u.CreatedAt, 0).UTC()}
}

// writeAuthError maps service errors to responses, returning false if err is
// not one it knows (the caller then reports an internal error).
func writeAuthError(w http.ResponseWriter, err error) bool {
	var fe *auth.FieldError
	switch {
	case errors.Is(err, auth.ErrUsernameTaken), errors.Is(err, auth.ErrEmailTaken):
		errors.As(err, &fe)
		writeFieldError(w, http.StatusConflict, fe)
	case errors.As(err, &fe):
		writeFieldError(w, http.StatusBadRequest, fe)
	case errors.Is(err, auth.ErrInvalidInvite):
		writeError(w, http.StatusForbidden, "invalid_invite", err.Error())
	default:
		return false
	}
	return true
}

func writeRateLimited(w http.ResponseWriter, retryAfter time.Duration) {
	secs := int(retryAfter / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, apiError{
		Error: "rate_limited", Message: "too many attempts, try again later",
		Params: map[string]any{"retry_after_seconds": secs},
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.SessionCookieName(),
		Value:    token,
		Path:     "/",
		MaxAge:   int(auth.SessionTTL / time.Second),
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     s.cfg.SessionCookieName(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies(),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	meta := s.clientMeta(r)
	account := strings.ToLower(strings.TrimSpace(req.Login))

	// Per-IP limit counts every attempt; per-account limit counts failures only,
	// so an attacker can't lock out a user from a single IP indefinitely.
	if !s.loginByIP.Allow(meta.IP) || s.loginByAccount.Blocked(account) {
		s.auth.Audit(r.Context(), "", "login.rate_limited", meta, map[string]any{"login": account})
		writeRateLimited(w, loginWindow)
		return
	}

	token, u, err := s.auth.Login(r.Context(), req.Login, req.Password, meta)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		s.loginByAccount.Allow(account)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.loginByAccount.Reset(account)
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, toUserDTO(u))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.Logout(r.Context(), auth.TokenFrom(r.Context())); err != nil {
		s.internalError(w, r, err)
		return
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	writeJSON(w, http.StatusOK, toUserDTO(u))
}

func (s *Server) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Locale *string `json:"locale"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if req.Locale != nil {
		var err error
		if u, err = s.auth.SetLocale(r.Context(), u.ID, *req.Locale); err != nil {
			if !writeAuthError(w, err) {
				s.internalError(w, r, err)
			}
			return
		}
	}
	writeJSON(w, http.StatusOK, toUserDTO(u))
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email        string `json:"email"`
		Role         string `json:"role"`
		ExpiresHours int    `json:"expires_hours"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = auth.RoleUser
	}
	admin, _ := auth.UserFrom(r.Context())
	ttl := time.Duration(req.ExpiresHours) * time.Hour
	token, expires, err := s.auth.CreateInvite(r.Context(), admin, req.Email, req.Role, ttl, s.clientMeta(r))
	if err != nil {
		if !writeAuthError(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	link := s.cfg.BaseURL.JoinPath("register")
	link.RawQuery = url.Values{"invite": {token}}.Encode()
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      token,
		"url":        link.String(),
		"expires_at": expires.UTC(),
	})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Invite   string `json:"invite"`
		Username string `json:"username"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Locale   string `json:"locale"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	meta := s.clientMeta(r)
	if !s.loginByIP.Allow(meta.IP) {
		writeRateLimited(w, loginWindow)
		return
	}
	// The client sends the language the page was shown in; otherwise use the browser's.
	if req.Locale == "" {
		req.Locale = locale.FromAcceptLanguage(r.Header.Get("Accept-Language"))
	}
	token, u, err := s.auth.Register(r.Context(), req.Invite, auth.NewUser{
		Username: req.Username, Email: req.Email, Password: req.Password, Locale: req.Locale,
	}, meta)
	if err != nil {
		if !writeAuthError(w, err) {
			s.internalError(w, r, err)
		}
		return
	}
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusCreated, toUserDTO(u))
}
