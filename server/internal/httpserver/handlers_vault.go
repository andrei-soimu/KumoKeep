package httpserver

import (
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
)

// The web app's view of the password vault. The vault itself is served to
// the Bitwarden apps under /vault (internal/vault).

type vaultDeviceDTO struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

func (s *Server) handleVaultStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.vault.Status(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := map[string]any{
		"enabled":           st.Enabled,
		"server_url":        s.cfg.BaseURL.String() + vault.Prefix,
		"registration_open": st.RegistrationOpen,
	}
	if st.Enabled {
		devices := make([]vaultDeviceDTO, len(st.Devices))
		for i, d := range st.Devices {
			devices[i] = vaultDeviceDTO(d)
		}
		resp["email"], resp["created_at"], resp["items"], resp["folders"], resp["devices"] =
			st.Email, st.CreatedAt, st.Items, st.Folders, devices
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleVaultRegistration(w http.ResponseWriter, r *http.Request) {
	until, err := s.vault.OpenRegistration(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"registration_open": until})
}

func (s *Server) handleVaultSignOutDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.SignOutDevice(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
