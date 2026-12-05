package httpserver

import (
	"net/http"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
)

// Shared vaults ("organizations" in the Bitwarden apps), managed from the
// web app. The browser makes and wraps every key; these handlers pass
// wrapped keys and encrypted names through to the vault service.

type vaultGrantDTO struct {
	ID            string `json:"id"`
	ReadOnly      bool   `json:"read_only"`
	HidePasswords bool   `json:"hide_passwords"`
}

func grantsFromDTO(in []vaultGrantDTO) []vault.CollectionGrant {
	out := make([]vault.CollectionGrant, len(in))
	for i, g := range in {
		out[i] = vault.CollectionGrant(g)
	}
	return out
}

func (s *Server) handleVaultOrgs(w http.ResponseWriter, r *http.Request) {
	orgs, err := s.vault.Orgs(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]map[string]any, len(orgs))
	for i, o := range orgs {
		members := make([]map[string]any, len(o.Members))
		for j, m := range o.Members {
			grants := make([]vaultGrantDTO, len(m.Collections))
			for k, g := range m.Collections {
				grants[k] = vaultGrantDTO(g)
			}
			members[j] = map[string]any{
				"id": m.ID, "user_id": m.UserID, "name": m.Name, "email": m.Email, "role": m.Role,
				"status": m.Status, "collections": grants,
			}
		}
		colls := make([]map[string]any, len(o.Collections))
		for j, c := range o.Collections {
			colls[j] = map[string]any{"id": c.ID, "name": c.Name, "items": c.Items}
		}
		out[i] = map[string]any{
			"id": o.ID, "name": o.Name, "role": o.Role, "status": o.Status, "key": o.Key,
			"members": members, "collections": colls,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"orgs": out})
}

func (s *Server) handleVaultCreateOrg(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"name"`
		Key            string `json:"key"`
		PublicKey      string `json:"public_key"`
		PrivateKey     string `json:"private_key"`
		CollectionName string `json:"collection_name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.vault.CreateOrg(r.Context(), currentUser(r), vault.NewOrg(req))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.org_created", s.clientMeta(r), map[string]any{"org": id})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleVaultRenameOrg(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.vault.RenameOrg(r.Context(), currentUser(r), r.PathValue("id"), req.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultDeleteOrg(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hash string `json:"master_password_hash"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.vault.DeleteOrg(r.Context(), currentUser(r), r.PathValue("id"), req.Hash); err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.org_deleted", s.clientMeta(r), map[string]any{"org": r.PathValue("id")})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultCandidate(w http.ResponseWriter, r *http.Request) {
	c, err := s.vault.FindCandidate(r.Context(), currentUser(r), r.PathValue("id"), r.URL.Query().Get("email"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"user_id": c.UserID, "name": c.Name, "email": c.Email, "public_key": c.PublicKey})
}

func (s *Server) handleVaultAddMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID      string          `json:"user_id"`
		Role        int             `json:"role"`
		Key         string          `json:"key"`
		Collections []vaultGrantDTO `json:"collections"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.vault.AddMember(r.Context(), currentUser(r), r.PathValue("id"), vault.NewMember{
		UserID: req.UserID, Role: req.Role, Key: req.Key, Collections: grantsFromDTO(req.Collections),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.org_member_added", s.clientMeta(r),
		map[string]any{"org": r.PathValue("id"), "member": req.UserID})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleVaultUpdateMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Role        int             `json:"role"`
		Collections []vaultGrantDTO `json:"collections"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.vault.UpdateMember(r.Context(), currentUser(r), r.PathValue("id"), r.PathValue("member"), req.Role, grantsFromDTO(req.Collections))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultRemoveMember(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.RemoveMember(r.Context(), currentUser(r), r.PathValue("id"), r.PathValue("member")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "vault.org_member_removed", s.clientMeta(r),
		map[string]any{"org": r.PathValue("id"), "member": r.PathValue("member")})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultAcceptOrg(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.AcceptOrg(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultLeaveOrg(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.LeaveOrg(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultCreateCollection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id, err := s.vault.CreateCollection(r.Context(), currentUser(r), r.PathValue("id"), req.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleVaultRenameCollection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.vault.RenameCollection(r.Context(), currentUser(r), r.PathValue("id"), r.PathValue("collection"), req.Name); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleVaultDeleteCollection(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.DeleteCollection(r.Context(), currentUser(r), r.PathValue("id"), r.PathValue("collection")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
