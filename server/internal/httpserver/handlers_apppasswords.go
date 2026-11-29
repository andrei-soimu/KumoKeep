package httpserver

import (
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

type appPasswordDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	LastIP     string     `json:"last_ip,omitempty"`
}

func toAppPasswordDTO(a store.AppPassword) appPasswordDTO {
	d := appPasswordDTO{ID: a.ID, Name: a.Name, CreatedAt: time.Unix(a.CreatedAt, 0).UTC(), LastIP: a.LastIP}
	if a.LastUsedAt.Valid {
		t := time.Unix(a.LastUsedAt.Int64, 0).UTC()
		d.LastUsedAt = &t
	}
	return d
}

func (s *Server) handleListAppPasswords(w http.ResponseWriter, r *http.Request) {
	aps, err := s.auth.ListAppPasswords(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]appPasswordDTO, len(aps))
	for i, a := range aps {
		out[i] = toAppPasswordDTO(a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"app_passwords": out})
}

// POST /api/v1/app-passwords {"name": "..."}: the password is in this
// response only; the server keeps just its hash.
func (s *Server) handleCreateAppPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	ap, password, err := s.auth.CreateAppPassword(r.Context(), u, req.Name, s.clientMeta(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"app_password": toAppPasswordDTO(ap),
		"password":     password,
		"username":     u.Username,
		"webdav_url":   s.cfg.BaseURL.JoinPath(davPrefix).String() + "/",
	})
}

func (s *Server) handleRevokeAppPassword(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.RevokeAppPassword(r.Context(), currentUser(r), r.PathValue("id"), s.clientMeta(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
