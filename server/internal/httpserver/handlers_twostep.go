package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

// Two-step sign-in (docs/ARCHITECTURE.md#two-step-sign-in): finishing a
// pending sign-in, passkey sign-in, and the Security page.

// failAuth writes auth errors, including the per-account attempt limit.
func (s *Server) failAuth(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrTooManyAttempts):
		writeRateLimited(w, auth.RetryAfter)
	case errors.Is(err, auth.ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
	default:
		s.fail(w, r, err)
	}
}

// signedIn sets the session cookie and answers with the user.
func (s *Server) signedIn(w http.ResponseWriter, r *http.Request, token string, u userDTO) {
	s.setSessionCookie(w, token)
	writeJSON(w, http.StatusOK, u)
}

func writeSecondStep(w http.ResponseWriter, p *auth.SecondStepRequired) {
	writeJSON(w, http.StatusOK, map[string]any{"second_step": map[string]any{
		"token": p.Token, "methods": p.Methods, "expires_at": p.ExpiresAt,
	}})
}

func (s *Server) handleLoginSecondStep(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token  string `json:"token"`
		Method string `json:"method"`
		Code   string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// No per-IP limit: the pending sign-in can't be guessed, and wrong
	// codes count per account.
	token, u, err := s.auth.FinishSecondStep(r.Context(), req.Token, req.Method, req.Code, s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.signedIn(w, r, token, s.userDTO(r, u))
}

func (s *Server) handlePasskeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"` // a pending sign-in, or empty
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !s.loginByIP.Allow(s.clientIP(r)) {
		writeRateLimited(w, loginWindow)
		return
	}
	token, options, err := s.auth.BeginPasskeyLogin(r.Context(), req.Token)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "options": options})
}

func (s *Server) handlePasskeyLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token      string          `json:"token"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	token, u, err := s.auth.FinishPasskeyLogin(r.Context(), req.Token, req.Credential, s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	s.signedIn(w, r, token, s.userDTO(r, u))
}

type passkeyDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Synced     bool       `json:"synced"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func toPasskeyDTO(p auth.Passkey) passkeyDTO {
	return passkeyDTO{ID: p.ID, Name: p.Name, Synced: p.Synced, CreatedAt: p.CreatedAt, LastUsedAt: p.LastUsedAt}
}

func (s *Server) handleTwoStepStatus(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	t, err := s.auth.TwoStepStatus(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	keys := make([]passkeyDTO, len(t.Passkeys))
	for i, p := range t.Passkeys {
		keys[i] = toPasskeyDTO(p)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":             t.TOTP || len(t.Passkeys) > 0,
		"totp":                t.TOTP,
		"passkeys":            keys,
		"recovery_codes_left": t.RecoveryCodesLeft,
	})
}

type passwordRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	setup, err := s.auth.StartTOTP(r.Context(), u, req.Password)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret": setup.Secret, "uri": setup.URI, "expires_at": setup.ExpiresAt,
		"qr": map[string]any{"size": setup.QRSize, "modules": setup.QRModules},
	})
}

func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	codes, err := s.auth.EnableTOTP(r.Context(), u.ID, req.Code, auth.TokenFrom(r.Context()), s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if err := s.auth.DisableTOTP(r.Context(), u, req.Password, s.clientMeta(r)); err != nil {
		s.failAuth(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePasskeyOptions(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	token, options, err := s.auth.BeginPasskeyRegistration(r.Context(), u, req.Password)
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "options": options})
}

func (s *Server) handleAddPasskey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token      string          `json:"token"`
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	p, codes, err := s.auth.FinishPasskeyRegistration(r.Context(), u.ID, req.Token, req.Name, req.Credential,
		auth.TokenFrom(r.Context()), s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"passkey": toPasskeyDTO(p), "recovery_codes": codes})
}

func (s *Server) handleRenamePasskey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if err := s.auth.RenamePasskey(r.Context(), u.ID, r.PathValue("id"), req.Name); err != nil {
		s.failAuth(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if err := s.auth.DeletePasskey(r.Context(), u, r.PathValue("id"), req.Password, s.clientMeta(r)); err != nil {
		s.failAuth(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var req passwordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	codes, err := s.auth.RegenerateRecoveryCodes(r.Context(), u, req.Password, s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}
