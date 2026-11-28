package httpserver

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

// Resumable uploads: the tus 1.0.0 protocol (https://tus.io/protocols/resumable-upload),
// with the creation, termination and expiration extensions.
//
// Upload-Metadata keys (values base64, per tus):
//
//	parent_id     folder to upload into (required)
//	name          file name (required)
//	base_version  version of the file being replaced; 0 or absent for a new file
//	sha256        expected SHA-256, hex; verified on completion
//	mtime_ms      modification time, Unix ms
//
// When the last byte is received, the response carries Kumokeep-Node-Id and
// Kumokeep-Node-Version for the created or updated file.

const tusVersion = "1.0.0"

func (s *Server) tusHeaders(w http.ResponseWriter) {
	w.Header().Set("Tus-Resumable", tusVersion)
}

// tusCheck rejects requests from clients speaking another tus version.
func (s *Server) tusCheck(w http.ResponseWriter, r *http.Request) bool {
	s.tusHeaders(w)
	if r.Header.Get("Tus-Resumable") != tusVersion {
		w.Header().Set("Tus-Version", tusVersion)
		writeError(w, http.StatusPreconditionFailed, "bad_request", "Tus-Resumable: 1.0.0 required")
		return false
	}
	return true
}

func uploadURL(id string) string { return "/api/v1/uploads/" + id }

func setNodeHeaders(w http.ResponseWriter, n *files.Node) {
	if n != nil {
		w.Header().Set("Kumokeep-Node-Id", n.ID)
		w.Header().Set("Kumokeep-Node-Version", strconv.FormatInt(n.Version, 10))
	}
}

// OPTIONS /api/v1/uploads: tus capability discovery (no authentication needed).
func (s *Server) handleUploadOptions(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	s.tusHeaders(w)
	h.Set("Tus-Version", tusVersion)
	h.Set("Tus-Extension", "creation,termination,expiration")
	h.Set("Tus-Max-Size", strconv.FormatInt(s.files.MaxUploadBytes, 10))
	w.WriteHeader(http.StatusNoContent)
}

func parseTusMetadata(h string) (map[string]string, error) {
	out := map[string]string{}
	for _, pair := range strings.Split(h, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		key, val, _ := strings.Cut(pair, " ")
		b, err := base64.StdEncoding.DecodeString(val)
		if err != nil {
			return nil, &apperr.Error{Code: "invalid_upload", Field: key, Msg: "metadata values must be base64"}
		}
		out[key] = string(b)
	}
	return out, nil
}

func (s *Server) handleCreateUpload(w http.ResponseWriter, r *http.Request) {
	if !s.tusCheck(w, r) {
		return
	}
	length, err := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
	if err != nil {
		s.fail(w, r, &apperr.Error{Code: "invalid_upload", Field: "Upload-Length", Msg: "Upload-Length required"})
		return
	}
	md, err := parseTusMetadata(r.Header.Get("Upload-Metadata"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	req := files.UploadRequest{ParentID: md["parent_id"], Name: md["name"], Length: length}
	bad := func(field string) {
		s.fail(w, r, &apperr.Error{Code: "invalid_upload", Field: field, Msg: "invalid upload metadata: " + field})
	}
	if req.ParentID == "" {
		bad("parent_id")
		return
	}
	if v, ok := md["base_version"]; ok {
		if req.BaseVersion, err = strconv.ParseInt(v, 10, 64); err != nil || req.BaseVersion < 0 {
			bad("base_version")
			return
		}
	}
	if v, ok := md["mtime_ms"]; ok {
		if req.MtimeMs, err = strconv.ParseInt(v, 10, 64); err != nil {
			bad("mtime_ms")
			return
		}
	}
	if v, ok := md["sha256"]; ok {
		if req.SHA256, err = hex.DecodeString(v); err != nil {
			bad("sha256")
			return
		}
	}

	up, node, err := s.files.CreateUpload(r.Context(), currentUser(r), req)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Location", uploadURL(up.ID))
	w.Header().Set("Upload-Expires", time.Unix(up.ExpiresAt, 0).UTC().Format(http.TimeFormat))
	setNodeHeaders(w, node)
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) handleUploadHead(w http.ResponseWriter, r *http.Request) {
	if !s.tusCheck(w, r) {
		return
	}
	up, err := s.files.GetUpload(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		w.WriteHeader(http.StatusNotFound) // HEAD: no body
		return
	}
	h := w.Header()
	h.Set("Upload-Offset", strconv.FormatInt(up.Received, 10))
	h.Set("Upload-Length", strconv.FormatInt(up.Length, 10))
	h.Set("Upload-Expires", time.Unix(up.ExpiresAt, 0).UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleUploadPatch(w http.ResponseWriter, r *http.Request) {
	if !s.tusCheck(w, r) {
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/offset+octet-stream" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "expected application/offset+octet-stream")
		return
	}
	offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
	if err != nil || offset < 0 {
		s.fail(w, r, &apperr.Error{Code: "invalid_upload", Field: "Upload-Offset", Msg: "Upload-Offset required"})
		return
	}
	up, node, err := s.files.WriteUpload(r.Context(), currentUser(r), r.PathValue("id"), offset, r.Body)
	if err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) {
			s.fail(w, r, err)
			return
		}
		// Connection or disk trouble mid-body. What arrived is kept: the
		// client asks HEAD for the offset and resumes.
		s.log.Warn("upload interrupted", "upload", r.PathValue("id"), "received", up.Received, "err", err)
		w.Header().Set("Upload-Offset", strconv.FormatInt(up.Received, 10))
		writeError(w, http.StatusInternalServerError, "internal", "upload interrupted; resume from Upload-Offset")
		return
	}
	w.Header().Set("Upload-Offset", strconv.FormatInt(up.Received, 10))
	w.Header().Set("Upload-Expires", time.Unix(up.ExpiresAt, 0).UTC().Format(http.TimeFormat))
	setNodeHeaders(w, node)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUploadDelete(w http.ResponseWriter, r *http.Request) {
	if !s.tusCheck(w, r) {
		return
	}
	if err := s.files.TerminateUpload(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
