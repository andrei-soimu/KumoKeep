package httpserver

import (
	"net/http"
	"strconv"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
)

// Vault backups for the desktop client (the vault.backup permission). The
// backup is still encrypted; restoring sends items the client re-encrypted
// with the current vault's key. See docs/ARCHITECTURE.md#password-backups.

const maxRestoreBody = 50 << 20

func (s *Server) handleVaultBackup(w http.ResponseWriter, r *http.Request) {
	b, err := s.vault.Backup(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(b)
}

func (s *Server) handleVaultRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"master_password_hash"`
		vault.Import
	}
	if !decodeJSONLimit(w, r, &req, maxRestoreBody) {
		return
	}
	if err := s.vault.Restore(r.Context(), currentUser(r), req.Hash, req.Import); err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.restored", s.clientMeta(r),
		map[string]any{"items": len(req.Ciphers), "folders": len(req.Folders)})
	w.WriteHeader(http.StatusNoContent)
}
