package httpserver

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/notes"
)

type noteDTO struct {
	ID       string    `json:"id"`
	Path     string    `json:"path"`
	Notebook string    `json:"notebook"`
	Title    string    `json:"title"`
	Tags     []string  `json:"tags"`
	Snippet  string    `json:"snippet"`
	Size     int64     `json:"size"`
	MtimeMs  int64     `json:"mtime_ms"`
	Version  int64     `json:"version"`
	Match    []segment `json:"match,omitempty"`
	// Links: the note's links that point to a note, when it was read or
	// saved (not in lists).
	Links *[]linkDTO `json:"links,omitempty"`
}

type linkDTO struct {
	Key   string `json:"key"`
	ID    string `json:"id"`
	Title string `json:"title"`
}

// withLinks adds the resolved links in content to a note read or saved.
func (s *Server) withLinks(r *http.Request, n notes.Note, content []byte) (noteDTO, error) {
	dto := toNoteDTO(n)
	links, err := s.notes.Links(r.Context(), currentUser(r), n.Path, content)
	if err != nil {
		return dto, err
	}
	out := make([]linkDTO, len(links))
	for i, l := range links {
		out[i] = linkDTO{Key: l.Key, ID: l.Note.ID, Title: l.Note.Title}
	}
	dto.Links = &out
	return dto, nil
}

type segment struct {
	Text string `json:"text"`
	Hit  bool   `json:"hit,omitempty"`
}

func toNoteDTO(n notes.Note) noteDTO {
	tags := n.Tags
	if tags == nil {
		tags = []string{}
	}
	return noteDTO{
		ID: n.ID, Path: n.Path, Notebook: n.Notebook, Title: n.Title, Tags: tags, Snippet: n.Snippet,
		Size: n.Size, MtimeMs: n.MtimeMs, Version: n.Version,
	}
}

// handleListNotes lists notes, or searches them with ?q=.
func (s *Server) handleListNotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opt := notes.ListOptions{Notebook: strings.Trim(q.Get("notebook"), "/"), Tag: q.Get("tag")}
	out := []noteDTO{}
	if text := strings.TrimSpace(q.Get("q")); text != "" {
		hits, err := s.notes.Search(r.Context(), currentUser(r), text, opt)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, h := range hits {
			d := toNoteDTO(h.Note)
			for _, m := range h.Match {
				d.Match = append(d.Match, segment{Text: m.Text, Hit: m.Hit})
			}
			out = append(out, d)
		}
	} else {
		list, err := s.notes.List(r.Context(), currentUser(r), opt)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, n := range list {
			out = append(out, toNoteDTO(n))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"notes": out})
}

func (s *Server) handleNotesOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.notes.Overview(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type notebookDTO struct {
		Path  string `json:"path"`
		Count int    `json:"count"`
	}
	type tagDTO struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	resp := struct {
		FolderID  *string       `json:"folder_id"`
		Total     int           `json:"total"`
		Notebooks []notebookDTO `json:"notebooks"`
		Tags      []tagDTO      `json:"tags"`
	}{Total: ov.Total, Notebooks: []notebookDTO{}, Tags: []tagDTO{}}
	if ov.FolderID != "" {
		resp.FolderID = &ov.FolderID
	}
	for _, nb := range ov.Notebooks {
		resp.Notebooks = append(resp.Notebooks, notebookDTO(nb))
	}
	for _, t := range ov.Tags {
		resp.Tags = append(resp.Tags, tagDTO(t))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCreateNote(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Notebook string `json:"notebook"`
		Title    string `json:"title"`
		Content  string `json:"content"`
	}
	if !decodeJSONLimit(w, r, &req, notes.MaxNoteBytes*2) { // JSON escaping can double the size
		return
	}
	n, err := s.notes.Create(r.Context(), currentUser(r), req.Notebook, req.Title, []byte(req.Content))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(n.Version))
	writeJSON(w, http.StatusCreated, toNoteDTO(n))
}

func (s *Server) handleCreateNotebook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.Trim(req.Path, "/") == "" {
		s.fail(w, r, notes.ErrInvalidNotebook)
		return
	}
	if _, err := s.notes.EnsureNotebook(r.Context(), currentUser(r), req.Path); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"path": strings.Trim(req.Path, "/")})
}

func (s *Server) handleGetNote(w http.ResponseWriter, r *http.Request) {
	n, content, err := s.notes.Get(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dto, err := s.withLinks(r, n, content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	from, err := s.notes.LinkedFrom(r.Context(), currentUser(r), n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	linkedFrom := make([]noteDTO, len(from))
	for i, f := range from {
		linkedFrom[i] = toNoteDTO(f)
	}
	w.Header().Set("ETag", etag(n.Version))
	writeJSON(w, http.StatusOK, map[string]any{"note": dto, "content": string(content), "linked_from": linkedFrom})
}

var errVersionRequired = &apperr.Error{Code: "bad_request", Field: "If-Match",
	Msg: `saving a note needs If-Match with the version it was read at, e.g. "3"`}

// handleSaveNote replaces a note's Markdown: PUT with the text as the body
// (text/markdown or text/plain) and If-Match: "<version>".
func (s *Server) handleSaveNote(w http.ResponseWriter, r *http.Request) {
	mt, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "text/markdown" && mt != "text/plain" || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "expected text/markdown; charset=utf-8")
		return
	}
	version, err := ifMatchVersion(r)
	if err == nil && version == 0 {
		err = errVersionRequired
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, notes.MaxNoteBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.fail(w, r, notes.ErrNoteTooLarge.With(map[string]any{"max_bytes": notes.MaxNoteBytes}))
			return
		}
		s.fail(w, r, err)
		return
	}
	n, err := s.notes.Save(r.Context(), currentUser(r), r.PathValue("id"), version, content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dto, err := s.withLinks(r, n, content)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(n.Version))
	writeJSON(w, http.StatusOK, dto)
}

// handleNoteAttachment serves an image a note links to, for the preview.
// Only raster images, inline, under a sandboxing CSP.
func (s *Server) handleNoteAttachment(w http.ResponseWriter, r *http.Request) {
	link := r.URL.Query().Get("path")
	if link == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "path is required")
		return
	}
	f, n, err := s.notes.Attachment(r.Context(), currentUser(r), r.PathValue("id"), link)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", n.Mime)
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": n.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, "", time.UnixMilli(n.MtimeMs), f)
}

// handleAddNoteAttachment saves an image for a note: POST with the image as
// the body and ?name= its file name. It goes in the attachments folder next
// to the note; the response has the file and the link to put in the note.
func (s *Server) handleAddNoteAttachment(w http.ResponseWriter, r *http.Request) {
	body := http.MaxBytesReader(w, r.Body, notes.MaxAttachmentBytes)
	a, err := s.notes.AddAttachment(r.Context(), currentUser(r), r.PathValue("id"), r.URL.Query().Get("name"), body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			err = files.ErrUploadTooLarge.With(map[string]any{"max_bytes": notes.MaxAttachmentBytes})
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"file": toNodeDTO(a.Node), "link": a.Link, "alt": a.Alt})
}
