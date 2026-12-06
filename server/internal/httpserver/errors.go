package httpserver

import (
	"errors"
	"net/http"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// statusByCode maps error codes to HTTP statuses. Codes not listed are 400.
// Every code is documented in ErrorCode in api/openapi.yaml.
var statusByCode = map[string]int{
	"invalid_invite":          http.StatusForbidden,
	"root_readonly":           http.StatusForbidden,
	"not_found":               http.StatusNotFound,
	"username_taken":          http.StatusConflict,
	"email_taken":             http.StatusConflict,
	"name_taken":              http.StatusConflict,
	"version_conflict":        http.StatusConflict,
	"upload_offset_mismatch":  http.StatusConflict,
	"too_large":               http.StatusRequestEntityTooLarge,
	"upload_too_large":        http.StatusRequestEntityTooLarge,
	"upload_busy":             http.StatusLocked,
	"quota_exceeded":          http.StatusInsufficientStorage,
	"insufficient_scope":      http.StatusForbidden,
	"share_expired":           http.StatusGone,
	"cursor_expired":          http.StatusGone,
	"share_password_required": http.StatusUnauthorized,
	"wrong_share_password":    http.StatusForbidden,
	"note_too_large":          http.StatusRequestEntityTooLarge,
	"not_an_image":            http.StatusUnsupportedMediaType,
	"not_a_photo":             http.StatusNotFound,
	"thumbnail_pending":       http.StatusNotFound,
	"wrong_master_password":   http.StatusForbidden,
	"rate_limited":            http.StatusTooManyRequests,
	"vault_forbidden":         http.StatusForbidden,
	"vault_last_owner":        http.StatusConflict,
	"vault_member_exists":     http.StatusConflict,
	"vault_no_account":        http.StatusNotFound,
	"wrong_password":          http.StatusForbidden,
	"login_expired":           http.StatusUnauthorized,
	"wrong_two_step_code":     http.StatusUnauthorized,
	"passkey_failed":          http.StatusUnauthorized,
}

// fail writes the response for err: a translatable error with its status, or
// a generic 500 (logged) for anything else.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *apperr.Error
	if !errors.As(err, &e) {
		s.internalError(w, r, err)
		return
	}
	status, ok := statusByCode[e.Code]
	if !ok {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, apiError{Error: e.Code, Message: e.Msg, Field: e.Field, Params: e.Params})
}
