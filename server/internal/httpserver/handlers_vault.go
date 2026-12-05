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
		resp["two_factor"] = st.TwoFactor
		resp["attachment_bytes"] = st.AttachmentBytes
		resp["kdf"] = map[string]any{
			"type": st.KDF.Type, "iterations": st.KDF.Iterations, "memory": st.KDF.Memory, "parallelism": st.KDF.Parallelism,
		}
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

// The master password is changed in the browser: it derives the keys,
// fetches the wrapped user key with the current password's hash, re-wraps
// it with the new master key and sends that back. The server only ever
// sees hashes and wrapped keys.

func (s *Server) handleVaultUnlockKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"master_password_hash"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	keys, err := s.vault.UnlockKeys(r.Context(), currentUser(r), req.Hash)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"user_key": keys.UserKey, "public_key": keys.PublicKey, "private_key": keys.PrivateKey,
	})
}

func (s *Server) handleVaultMasterPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash    string `json:"master_password_hash"`
		NewHash string `json:"new_master_password_hash"`
		UserKey string `json:"user_key"`
		Hint    string `json:"hint"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.vault.ChangeMasterPassword(r.Context(), currentUser(r), vault.MasterPasswordChange{
		CurrentHash: req.Hash, NewHash: req.NewHash, UserKey: req.UserKey, Hint: req.Hint,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.master_password_changed", s.clientMeta(r), nil)
	w.WriteHeader(http.StatusNoContent)
}

// Two-step login: set-up needs the master password (proved by its hash, as
// above), then a code from the authenticator app turns it on.

func (s *Server) handleVaultTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"master_password_hash"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	st, err := s.vault.StartTwoFactor(r.Context(), currentUser(r), req.Hash)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret": st.Secret, "uri": st.URI, "expires_at": st.ExpiresAt,
		"qr": map[string]any{"size": st.QRSize, "modules": st.QRModules},
	})
}

func (s *Server) handleVaultTwoFactorEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	recovery, err := s.vault.EnableTwoFactor(r.Context(), currentUser(r), req.Code)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.two_factor_enabled", s.clientMeta(r), nil)
	writeJSON(w, http.StatusOK, map[string]string{"recovery_code": recovery})
}

func (s *Server) handleVaultTwoFactorDisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"master_password_hash"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.vault.DisableTwoFactor(r.Context(), currentUser(r), req.Hash); err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.two_factor_disabled", s.clientMeta(r), nil)
	w.WriteHeader(http.StatusNoContent)
}
