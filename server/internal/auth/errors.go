package auth

import (
	"errors"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// FieldError is a translatable validation error; see package apperr.
type FieldError = apperr.Error

var (
	ErrPasswordTooShort = &FieldError{Code: "password_too_short", Field: "password",
		Params: map[string]any{"min": MinPasswordLen}, Msg: "password must be at least 12 characters"}
	ErrPasswordTooLong = &FieldError{Code: "password_too_long", Field: "password",
		Params: map[string]any{"max": MaxPasswordLen}, Msg: "password must be at most 1024 bytes"}
	ErrInvalidUsername = &FieldError{Code: "invalid_username", Field: "username",
		Params: map[string]any{"min": 3, "max": 32},
		Msg:    "username must be 3-32 characters: lowercase letters, digits, '.', '_' or '-', starting with a letter or digit"}
	ErrInvalidEmail    = &FieldError{Code: "invalid_email", Field: "email", Msg: "invalid email address"}
	ErrInvalidRole     = &FieldError{Code: "invalid_role", Field: "role", Msg: "role must be 'admin' or 'user'"}
	ErrInvalidLocale   = &FieldError{Code: "invalid_locale", Field: "locale", Msg: "unsupported language"}
	ErrInviteEmail     = &FieldError{Code: "invite_email_mismatch", Field: "email", Msg: "this invite is for a different email address"}
	ErrUsernameTaken   = &FieldError{Code: "username_taken", Field: "username", Msg: "username already in use"}
	ErrEmailTaken      = &FieldError{Code: "email_taken", Field: "email", Msg: "email address already in use"}
	ErrUnknownUser     = &FieldError{Code: "unknown_user", Field: "user", Msg: "no such user"}
	ErrInvalidCategory = &FieldError{Code: "invalid_category", Field: "category", Msg: "unknown activity category"}
)

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUnauthenticated    = errors.New("not authenticated")
	ErrInvalidInvite      = apperr.New("invalid_invite", "invite is invalid or expired")
)
