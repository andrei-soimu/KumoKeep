package httpserver

import (
	"encoding/hex"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

type nodeDTO struct {
	ID        string     `json:"id"`
	ParentID  *string    `json:"parent_id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"`
	Path      string     `json:"path,omitempty"`
	Size      int64      `json:"size"`
	SHA256    string     `json:"sha256,omitempty"`
	Mime      string     `json:"mime,omitempty"`
	MtimeMs   int64      `json:"mtime_ms"`
	Version   int64      `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	TrashedAt *time.Time `json:"trashed_at,omitempty"`
}

func toNodeDTO(n files.Node) nodeDTO {
	d := nodeDTO{
		ID: n.ID, Name: n.Name, Kind: n.Kind, Path: n.Path, Size: n.Size, Mime: n.Mime,
		MtimeMs: n.MtimeMs, Version: n.Version,
		CreatedAt: time.Unix(n.CreatedAt, 0).UTC(), UpdatedAt: time.Unix(n.UpdatedAt, 0).UTC(),
	}
	if n.ParentID.Valid {
		d.ParentID = &n.ParentID.String
	}
	if n.Sha256 != nil {
		d.SHA256 = hex.EncodeToString(n.Sha256)
	}
	if n.TrashedAt.Valid {
		t := time.Unix(n.TrashedAt.Int64, 0).UTC()
		d.TrashedAt = &t
	}
	return d
}

func toNodeDTOs(ns []files.Node) []nodeDTO {
	out := make([]nodeDTO, len(ns))
	for i, n := range ns {
		out[i] = toNodeDTO(n)
	}
	return out
}

func etag(version int64) string { return `"` + strconv.FormatInt(version, 10) + `"` }

var errBadIfMatch = &apperr.Error{Code: "bad_request", Field: "If-Match", Msg: `If-Match must be a node version, e.g. "3"`}

// ifMatchVersion reads an optional If-Match: "<version>" header (0 = absent).
func ifMatchVersion(r *http.Request) (int64, error) {
	h := strings.TrimSpace(r.Header.Get("If-Match"))
	if h == "" {
		return 0, nil
	}
	v, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(h, "W/"), `"`), 10, 64)
	if err != nil || v <= 0 {
		return 0, errBadIfMatch
	}
	return v, nil
}

func currentUser(r *http.Request) string {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

func (s *Server) writeNode(w http.ResponseWriter, status int, n files.Node) {
	w.Header().Set("ETag", etag(n.Version))
	writeJSON(w, status, toNodeDTO(n))
}

// GET /api/v1/files?path=/a/b (default "/")
func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" {
		p = "/"
	}
	n, err := s.files.Resolve(r.Context(), currentUser(r), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeNode(w, http.StatusOK, n)
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	n, err := s.files.Get(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeNode(w, http.StatusOK, n)
}

func (s *Server) handleChildren(w http.ResponseWriter, r *http.Request) {
	ns, err := s.files.Children(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"children": toNodeDTOs(ns)})
}

// POST /api/v1/files/{id}/children {"name": "...", "kind": "dir"}. Files are created by uploading.
func (s *Server) handleCreateChild(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Kind != files.KindDir {
		s.fail(w, r, &apperr.Error{Code: "bad_request", Field: "kind", Msg: `kind must be "dir"; create files with an upload`})
		return
	}
	n, err := s.files.Mkdir(r.Context(), currentUser(r), r.PathValue("id"), req.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeNode(w, http.StatusCreated, n)
}

// PATCH /api/v1/files/{id} {"name"?: "...", "parent_id"?: "..."}, optional If-Match.
func (s *Server) handleMoveNode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	v, err := ifMatchVersion(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.files.Move(r.Context(), currentUser(r), r.PathValue("id"), req.ParentID, req.Name, v)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeNode(w, http.StatusOK, n)
}

// DELETE /api/v1/files/{id}, optional If-Match. Moves to the trash.
func (s *Server) handleTrashNode(w http.ResponseWriter, r *http.Request) {
	v, err := ifMatchVersion(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.files.Trash(r.Context(), currentUser(r), r.PathValue("id"), v); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/v1/files/{id}/content, with Range and If-None-Match support.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	f, n, err := s.files.Open(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	// Never render user content on our origin: always a download, sandboxed.
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": n.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	mt := n.Mime
	if mt == "" {
		mt = "application/octet-stream"
	}
	h.Set("Content-Type", mt)
	if n.Sha256 != nil {
		h.Set("ETag", `"`+hex.EncodeToString(n.Sha256)+`"`)
	}
	http.ServeContent(w, r, "", time.UnixMilli(n.MtimeMs), f)
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	used, quota, err := s.files.Usage(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	resp := map[string]any{"used_bytes": used, "quota_bytes": nil}
	if quota.Valid {
		resp["quota_bytes"] = quota.Int64
	}
	writeJSON(w, http.StatusOK, resp)
}

type trashDTO struct {
	nodeDTO
	OriginalPath string `json:"original_path"`
}

func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	items, err := s.files.ListTrash(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]trashDTO, len(items))
	for i, it := range items {
		out[i] = trashDTO{nodeDTO: toNodeDTO(it.Node), OriginalPath: it.OriginalPath}
		out[i].Path = ""
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	n, err := s.files.Restore(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.writeNode(w, http.StatusOK, n)
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	n, err := s.files.EmptyTrash(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": n})
}

func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	if err := s.files.Purge(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
