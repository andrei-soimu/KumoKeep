package httpserver

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

// Activity: the audit log, as a user's own list (Security page) and the
// administrators' list of everyone's.

type activityUserDTO struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

type activityDTO struct {
	ID        int64            `json:"id"`
	Event     string           `json:"event"`
	IP        string           `json:"ip"`
	UserAgent string           `json:"user_agent"`
	Detail    json.RawMessage  `json:"detail"`
	CreatedAt time.Time        `json:"created_at"`
	User      *activityUserDTO `json:"user,omitempty"` // admin list only; null for unknown usernames
}

var errInvalidPage = apperr.New("invalid_page", "before and limit must be positive whole numbers")

// activityFilter reads ?category=&before=&limit=.
func activityFilter(r *http.Request) (auth.AuditFilter, error) {
	before, err := queryInt(r, "before")
	if err != nil {
		return auth.AuditFilter{}, errInvalidPage
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return auth.AuditFilter{}, errInvalidPage
	}
	return auth.AuditFilter{Category: r.URL.Query().Get("category"), Before: before, Limit: int(limit)}, nil
}

func (s *Server) writeActivity(w http.ResponseWriter, r *http.Request, f auth.AuditFilter, withUser bool) {
	events, more, err := s.auth.AuditEvents(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]activityDTO, len(events))
	for i, e := range events {
		out[i] = activityDTO{ID: e.ID, Event: e.Event, IP: e.IP, UserAgent: e.UserAgent, Detail: e.Detail, CreatedAt: e.CreatedAt}
		if withUser && e.UserID != "" {
			out[i].User = &activityUserDTO{ID: e.UserID, Username: e.Username}
		}
	}
	var next *int64
	if more {
		next = &events[len(events)-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "next": next})
}

// GET /api/v1/account/activity?category=&before=&limit=
func (s *Server) handleMyActivity(w http.ResponseWriter, r *http.Request) {
	f, err := activityFilter(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f.UserID = currentUser(r)
	s.writeActivity(w, r, f, false)
}

// GET /api/v1/admin/activity?user=USERNAME&category=&before=&limit=
func (s *Server) handleAdminActivity(w http.ResponseWriter, r *http.Request) {
	f, err := activityFilter(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if name := r.URL.Query().Get("user"); name != "" {
		u, err := s.auth.UserByUsername(r.Context(), name)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		f.UserID = u.ID
	}
	s.writeActivity(w, r, f, true)
}
