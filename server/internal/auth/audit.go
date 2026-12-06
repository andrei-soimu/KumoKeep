package auth

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// AuditEvent is one row of the audit log, for the activity lists.
type AuditEvent struct {
	ID        int64
	UserID    string // empty for sign-ins with an unknown username
	Username  string // empty when there is no user, or it was deleted
	Event     string
	IP        string
	UserAgent string
	Detail    json.RawMessage
	CreatedAt time.Time
}

// AuditFilter narrows an activity list. The zero value is everything,
// newest first.
type AuditFilter struct {
	UserID   string // only this user's events
	Category string // one of AuditCategories, or "" for all
	Before   int64  // only events older than this ID (the previous page's last)
	Limit    int    // 1..MaxAuditPage; 0 means DefaultAuditPage
}

const (
	DefaultAuditPage = 50
	MaxAuditPage     = 200
)

// AuditCategories groups events for filtering: event-name prefixes (ending
// in ".") or exact names.
var AuditCategories = map[string][]string{
	"sign_in":  {"login."},
	"two_step": {"two_step."},
	"devices":  {"device.", "app_password."},
	"sharing":  {"share."},
	"vault":    {"vault."},
	"accounts": {"user.", "invite."},
	// Refused or suspicious, whatever the area.
	"problems": {
		"login.failed", "login.second_step_failed", "login.passkey_failed", "login.rate_limited",
		"device.code_rejected", "device.denied", "device.refresh_reuse_revoked",
	},
}

// AuditEvents lists audit events, newest first, and whether there are more
// (pass the last ID back as Before for the next page).
func (s *Service) AuditEvents(ctx context.Context, f AuditFilter) ([]AuditEvent, bool, error) {
	if f.Limit <= 0 {
		f.Limit = DefaultAuditPage
	}
	f.Limit = min(f.Limit, MaxAuditPage)

	var where []string
	var args []any
	if f.UserID != "" {
		where = append(where, "a.user_id = ?")
		args = append(args, f.UserID)
	}
	if f.Before > 0 {
		where = append(where, "a.id < ?")
		args = append(args, f.Before)
	}
	if f.Category != "" {
		names, ok := AuditCategories[f.Category]
		if !ok {
			return nil, false, ErrInvalidCategory
		}
		var or []string
		for _, n := range names {
			// GLOB, not LIKE: "_" in two_step is literal.
			if strings.HasSuffix(n, ".") {
				or = append(or, "a.event GLOB ?")
				args = append(args, n+"*")
			} else {
				or = append(or, "a.event = ?")
				args = append(args, n)
			}
		}
		where = append(where, "("+strings.Join(or, " OR ")+")")
	}
	q := `SELECT a.id, COALESCE(a.user_id, ''), COALESCE(u.username, ''), a.event, a.ip, a.user_agent, a.detail, a.created_at
		FROM audit_log a LEFT JOIN users u ON u.id = a.user_id`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY a.id DESC LIMIT ?"
	args = append(args, f.Limit+1)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		var detail string
		var at int64
		if err := rows.Scan(&e.ID, &e.UserID, &e.Username, &e.Event, &e.IP, &e.UserAgent, &detail, &at); err != nil {
			return nil, false, err
		}
		if json.Valid([]byte(detail)) {
			e.Detail = json.RawMessage(detail)
		} else {
			e.Detail = json.RawMessage("{}")
		}
		e.CreatedAt = time.Unix(at, 0).UTC()
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > f.Limit
	if more {
		out = out[:f.Limit]
	}
	return out, more, nil
}

// UserIDForLogin is the ID of the user a username or email address names, or
// "" if none: for auditing refused attempts against the right account.
func (s *Service) UserIDForLogin(ctx context.Context, login string) string {
	login = strings.TrimSpace(login)
	var u store.User
	var err error
	if strings.Contains(login, "@") {
		u, err = s.q.GetUserByEmail(ctx, login)
	} else {
		u, err = s.q.GetUserByUsername(ctx, strings.ToLower(login))
	}
	if err != nil {
		return ""
	}
	return u.ID
}
