package httpserver

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

type deviceDTO struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"`
	Scopes     []string  `json:"scopes"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	LastIP     string    `json:"last_ip"`
	Current    bool      `json:"current,omitempty"`
}

func toDeviceDTO(d store.Device) deviceDTO {
	return deviceDTO{
		ID: d.ID, Name: d.Name, Kind: d.Kind, Scopes: strings.Fields(d.Scopes),
		CreatedAt: time.Unix(d.CreatedAt, 0).UTC(), LastSeenAt: time.Unix(d.LastSeenAt, 0).UTC(), LastIP: d.LastIP,
	}
}

// POST /api/v1/devices/authorize: the approval page's Approve / Deny.
// Returns the URL to send the browser to: the device's loopback redirect
// with a code (approve) or error=access_denied (deny). The redirect URI is
// validated in both cases, so this can't be used as an open redirect.
func (s *Server) handleDeviceAuthorize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceName          string   `json:"device_name"`
		DeviceKind          string   `json:"device_kind"`
		Scopes              []string `json:"scopes"`
		RedirectURI         string   `json:"redirect_uri"`
		CodeChallenge       string   `json:"code_challenge"`
		CodeChallengeMethod string   `json:"code_challenge_method"`
		State               string   `json:"state"`
		Approve             bool     `json:"approve"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	areq := auth.AuthorizeRequest{
		DeviceName: req.DeviceName, DeviceKind: req.DeviceKind, Scopes: req.Scopes, RedirectURI: req.RedirectURI,
		CodeChallenge: req.CodeChallenge, CodeChallengeMethod: req.CodeChallengeMethod, State: req.State,
	}
	if _, _, err := auth.ValidateAuthorizeRequest(areq); err != nil {
		s.fail(w, r, err)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	if !req.Approve {
		s.auth.Audit(r.Context(), u.ID, "device.denied", s.clientMeta(r), map[string]any{"name": req.DeviceName})
		writeJSON(w, http.StatusOK, map[string]string{
			"redirect_url": auth.RedirectWith(req.RedirectURI, url.Values{"error": {"access_denied"}, "state": {req.State}}),
		})
		return
	}
	code, err := s.auth.Authorize(r.Context(), u, areq, s.clientMeta(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"redirect_url": auth.RedirectWith(req.RedirectURI, url.Values{"code": {code}, "state": {req.State}}),
	})
}

var errBadGrantType = &apperr.Error{Code: "bad_request", Field: "grant_type",
	Msg: `grant_type must be "authorization_code" or "refresh_token"`}

// POST /api/v1/devices/token: exchange a code, or rotate a refresh token.
// Unauthenticated (the code or refresh token is the credential), rate-limited.
func (s *Server) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GrantType    string `json:"grant_type"`
		Code         string `json:"code"`
		CodeVerifier string `json:"code_verifier"`
		RedirectURI  string `json:"redirect_uri"`
		RefreshToken string `json:"refresh_token"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	meta := s.clientMeta(r)
	if !s.tokenByIP.Allow(meta.IP) {
		writeRateLimited(w, loginWindow)
		return
	}
	var (
		t   auth.Tokens
		d   store.Device
		err error
	)
	switch req.GrantType {
	case "authorization_code":
		t, d, err = s.auth.ExchangeCode(r.Context(), req.Code, req.CodeVerifier, req.RedirectURI, meta)
	case "refresh_token":
		t, d, err = s.auth.Refresh(r.Context(), req.RefreshToken, meta)
	default:
		err = errBadGrantType
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeTokens(w, t, d)
}

func writeTokens(w http.ResponseWriter, t auth.Tokens, d store.Device) {
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  t.AccessToken,
		"refresh_token": t.RefreshToken,
		"token_type":    "Bearer",
		"expires_in":    t.ExpiresIn,
		"device":        toDeviceDTO(d),
	})
}

// POST /api/v1/devices/login: the mobile app's sign-in with a password
// (docs/ARCHITECTURE.md#app-sign-in). Answers with tokens like
// /devices/token, or with a second step to finish at
// /devices/login/second-step. Same limits as the web sign-in.
func (s *Server) handleDeviceLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login      string `json:"login"`
		Password   string `json:"password"`
		DeviceName string `json:"device_name"`
		DeviceKind string `json:"device_kind"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	meta := s.clientMeta(r)
	account := strings.ToLower(strings.TrimSpace(req.Login))
	if !s.loginByIP.Allow(meta.IP) || s.loginByAccount.Blocked(account) {
		s.auth.Audit(r.Context(), s.auth.UserIDForLogin(r.Context(), req.Login), "login.rate_limited", meta, map[string]any{"login": account})
		writeRateLimited(w, loginWindow)
		return
	}
	t, d, err := s.auth.DeviceLogin(r.Context(), req.Login, req.Password,
		auth.DeviceSignIn{Name: req.DeviceName, Kind: req.DeviceKind}, meta)
	var second *auth.SecondStepRequired
	switch {
	case errors.As(err, &second):
		s.loginByAccount.Reset(account)
		writeSecondStep(w, second)
	case errors.Is(err, auth.ErrInvalidCredentials):
		s.loginByAccount.Allow(account)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
	case err != nil:
		s.fail(w, r, err)
	default:
		s.loginByAccount.Reset(account)
		writeTokens(w, t, d)
	}
}

// POST /api/v1/devices/login/second-step: finish an app sign-in with an
// authenticator or recovery code.
func (s *Server) handleDeviceLoginSecondStep(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token  string `json:"token"`
		Method string `json:"method"`
		Code   string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	t, d, err := s.auth.FinishDeviceSecondStep(r.Context(), req.Token, req.Method, req.Code, s.clientMeta(r))
	if err != nil {
		s.failAuth(w, r, err)
		return
	}
	writeTokens(w, t, d)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devs, err := s.auth.ListDevices(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]deviceDTO, len(devs))
	for i, d := range devs {
		out[i] = toDeviceDTO(d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeDevice(r.Context(), currentUser(r), r.PathValue("id"), s.clientMeta(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/v1/devices/current: a device signing itself out.
func (s *Server) handleRevokeCurrentDevice(w http.ResponseWriter, r *http.Request) {
	d, isDevice := auth.DeviceFrom(r.Context())
	if !isDevice {
		writeError(w, http.StatusBadRequest, "bad_request", "only a device token can sign out its device; browsers use /auth/logout")
		return
	}
	if err := s.auth.RevokeDevice(r.Context(), d.UserID, d.ID, s.clientMeta(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
