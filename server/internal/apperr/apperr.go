// Package apperr defines the translatable error type shared by all services.
//
// Code is a stable identifier documented in api/openapi.yaml (ErrorCode);
// clients turn it into a message in the user's language using Field and
// Params. Msg is English, for developers and logs only.
package apperr

type Error struct {
	Code   string
	Field  string
	Params map[string]any
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

// Is makes errors.Is match on the code, so an error carrying params
// (e.g. a version conflict with the current version) still matches its sentinel.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code
}

// New returns an error without field or params.
func New(code, msg string) *Error { return &Error{Code: code, Msg: msg} }

// With returns a copy of e carrying params, leaving the sentinel unchanged.
func (e *Error) With(params map[string]any) *Error {
	c := *e
	c.Params = params
	return &c
}
