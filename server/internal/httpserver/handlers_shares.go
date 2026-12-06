package httpserver

import (
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/geostrip"
)

// Share links. Owners manage them under /api/v1/files/{id}/shares and
// /api/v1/shares; visitors use /api/v1/public/shares/{token} (no login) and
// the web page /s/{token}.

type shareDTO struct {
	ID             string     `json:"id"`
	NodeID         string     `json:"node_id"`
	URL            string     `json:"url"`
	Name           string     `json:"name"`
	Kind           string     `json:"kind"`
	Path           string     `json:"path"`
	HasPassword    bool       `json:"has_password"`
	ExpiresAt      *time.Time `json:"expires_at"`
	CreatedAt      time.Time  `json:"created_at"`
	Downloads      int64      `json:"downloads"`
	LastAccessedAt *time.Time `json:"last_accessed_at"`
	// Available is false while the item is in the trash or after expiry.
	Available bool `json:"available"`
}

func unixPtr(v int64, ok bool) *time.Time {
	if !ok {
		return nil
	}
	t := time.Unix(v, 0).UTC()
	return &t
}

func (s *Server) shareURL(token string) string {
	return s.cfg.BaseURL.JoinPath("s", token).String()
}

func (s *Server) toShareDTO(sh files.Share) shareDTO {
	return shareDTO{
		ID: sh.ID, NodeID: sh.NodeID, URL: s.shareURL(sh.Token), Name: sh.Node.Name, Kind: sh.Node.Kind,
		Path: sh.Node.Path, HasPassword: sh.PasswordHash.Valid,
		ExpiresAt: unixPtr(sh.ExpiresAt.Int64, sh.ExpiresAt.Valid), CreatedAt: time.Unix(sh.CreatedAt, 0).UTC(),
		Downloads: sh.Downloads, LastAccessedAt: unixPtr(sh.LastAccessedAt.Int64, sh.LastAccessedAt.Valid),
		Available: sh.Live && !sh.Expired(time.Now()),
	}
}

func (s *Server) writeShares(w http.ResponseWriter, shares []files.Share) {
	out := make([]shareDTO, len(shares))
	for i, sh := range shares {
		out[i] = s.toShareDTO(sh)
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

// POST /api/v1/files/{id}/shares {"password"?: "...", "expires_at"?: RFC 3339}
func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password  string     `json:"password"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	sh, err := s.files.CreateShare(r.Context(), currentUser(r), r.PathValue("id"), req.Password, req.ExpiresAt)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "share.created", s.clientMeta(r),
		map[string]any{"share": sh.ID, "node": sh.NodeID, "password": req.Password != "", "expires": req.ExpiresAt != nil})
	writeJSON(w, http.StatusCreated, s.toShareDTO(sh))
}

func (s *Server) handleListNodeShares(w http.ResponseWriter, r *http.Request) {
	shares, err := s.files.ListNodeShares(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeShares(w, shares)
}

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	shares, err := s.files.ListShares(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeShares(w, shares)
}

func (s *Server) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	if err := s.files.RevokeShare(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.auth.Audit(r.Context(), currentUser(r), "share.revoked", s.clientMeta(r), map[string]any{"share": r.PathValue("id")})
	w.WriteHeader(http.StatusNoContent)
}

// --- Public side ---

type publicNodeDTO struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Path    string `json:"path"` // relative to the shared item
	Size    int64  `json:"size"`
	Mime    string `json:"mime,omitempty"`
	MtimeMs int64  `json:"mtime_ms"`
}

func toPublicNode(n files.Node) publicNodeDTO {
	return publicNodeDTO{Name: n.Name, Kind: n.Kind, Path: n.Path, Size: n.Size, Mime: n.Mime, MtimeMs: n.MtimeMs}
}

func shareAccessToken(r *http.Request) string {
	if t := r.Header.Get("Kumokeep-Share-Access"); t != "" {
		return t
	}
	return r.URL.Query().Get("access")
}

// openShare looks up the link and applies the per-IP miss limit, so random
// token guessing is throttled on top of being infeasible.
func (s *Server) openShare(w http.ResponseWriter, r *http.Request) (files.PublicShare, bool) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	ip := s.clientIP(r)
	if s.shareMissByIP.Blocked(ip) {
		writeRateLimited(w, loginWindow)
		return files.PublicShare{}, false
	}
	ps, err := s.files.OpenShare(r.Context(), r.PathValue("token"))
	if err != nil {
		if errors.Is(err, files.ErrNotFound) {
			s.shareMissByIP.Allow(ip)
		}
		s.fail(w, r, err)
		return files.PublicShare{}, false
	}
	return ps, true
}

// requireShareAccess also checks the password (via an unlock access token).
func (s *Server) requireShareAccess(w http.ResponseWriter, r *http.Request) (files.PublicShare, bool) {
	ps, ok := s.openShare(w, r)
	if !ok {
		return ps, false
	}
	if err := s.files.CheckShareAccess(ps, shareAccessToken(r)); err != nil {
		s.fail(w, r, err)
		return ps, false
	}
	return ps, true
}

// GET /api/v1/public/shares/{token}: what the link points to. Behind a
// password only password_required is returned, not even the name.
func (s *Server) handlePublicShare(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.openShare(w, r)
	if !ok {
		return
	}
	resp := map[string]any{"password_required": ps.NeedsPassword(), "expires_at": unixPtr(ps.ExpiresAt.Int64, ps.ExpiresAt.Valid)}
	if s.files.CheckShareAccess(ps, shareAccessToken(r)) == nil {
		root := ps.Root
		root.Path = "/"
		resp["item"] = toPublicNode(root)
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/v1/public/shares/{token}/unlock {"password": "..."}
func (s *Server) handleUnlockShare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ps, ok := s.openShare(w, r)
	if !ok {
		return
	}
	key := s.clientIP(r) + "|" + ps.ID
	if s.shareUnlockFails.Blocked(key) {
		writeRateLimited(w, loginWindow)
		return
	}
	tok, err := s.files.UnlockShare(ps, req.Password)
	if errors.Is(err, files.ErrWrongSharePassword) {
		s.shareUnlockFails.Allow(key)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": tok, "expires_in": int(files.ShareAccessTTL / time.Second)})
}

// GET /api/v1/public/shares/{token}/children?path=/sub
func (s *Server) handlePublicShareChildren(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.requireShareAccess(w, r)
	if !ok {
		return
	}
	dir, kids, err := s.files.ShareChildren(r.Context(), ps, r.URL.Query().Get("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]publicNodeDTO, len(kids))
	for i, k := range kids {
		out[i] = toPublicNode(k)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folder": toPublicNode(dir), "children": out})
}

// GET /api/v1/public/shares/{token}/content?path=/sub/file&access=...
func (s *Server) handlePublicShareContent(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.requireShareAccess(w, r)
	if !ok {
		return
	}
	f, n, err := s.files.ShareOpen(r.Context(), ps, r.URL.Query().Get("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	mt := n.Mime
	if mt == "" {
		mt = "application/octet-stream"
	}
	h.Set("Content-Type", mt)
	// Where a photo or video was taken is left out (docs/ARCHITECTURE.md#files):
	// the same bytes otherwise, so ranges and seeking still work.
	var body io.ReadSeeker = f
	tag := ""
	if patches := geostrip.Patches(f, n.Size); len(patches) > 0 {
		body, tag = geostrip.NewReader(f, patches), "-nogps"
	}
	if n.Sha256 != nil {
		h.Set("ETag", `"`+hex.EncodeToString(n.Sha256)+tag+`"`)
	}
	if rg := r.Header.Get("Range"); r.Method == http.MethodGet && (rg == "" || strings.HasPrefix(rg, "bytes=0-")) {
		s.files.CountShareDownload(r.Context(), ps)
	}
	http.ServeContent(w, r, "", time.UnixMilli(n.MtimeMs), body)
}
