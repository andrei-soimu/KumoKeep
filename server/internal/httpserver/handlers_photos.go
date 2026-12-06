package httpserver

import (
	"encoding/hex"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
)

type photoDTO struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	Version int64  `json:"version"`
	// TakenAt is "2026-12-01T14:03:00Z" for an instant, or without the Z for
	// a camera's wall-clock time whose zone isn't known (show it as is).
	TakenAt      string   `json:"taken_at"`
	Width        int      `json:"width"`
	Height       int      `json:"height"`
	DurationMs   int64    `json:"duration_ms,omitempty"`
	Camera       string   `json:"camera,omitempty"`
	Latitude     *float64 `json:"latitude,omitempty"`
	Longitude    *float64 `json:"longitude,omitempty"`
	State        string   `json:"state"`
	ThumbVersion int64    `json:"thumb_version"`
	Albums       []string `json:"albums,omitempty"`
}

func toPhotoDTO(p photos.Photo) photoDTO {
	return photoDTO{
		ID: p.ID, Path: p.Path, Name: path.Base(p.Path), Kind: p.Kind, Mime: p.Mime, Size: p.Size, Version: p.Version,
		TakenAt: takenAt(p), Width: p.Width, Height: p.Height, DurationMs: p.DurationMs,
		Camera: p.Camera, Latitude: p.Lat, Longitude: p.Lon, State: p.State, ThumbVersion: p.ThumbVersion,
	}
}

func takenAt(p photos.Photo) string {
	if p.TakenLocal {
		return p.Taken.Format("2006-01-02T15:04:05")
	}
	return p.Taken.Format("2006-01-02T15:04:05Z")
}

func (s *Server) handleTimeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	page, err := s.photos.Timeline(r.Context(), currentUser(r), photos.TimelineOptions{
		Album: q.Get("album"), NoAlbum: q.Get("no_album") == "true", Cursor: q.Get("cursor"), Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]photoDTO, len(page.Photos))
	for i, p := range page.Photos {
		out[i] = toPhotoDTO(p)
	}
	var next *string
	if page.Next != "" {
		next = &page.Next
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": out, "next": next, "processing": page.Processing})
}

func (s *Server) handleGetPhoto(w http.ResponseWriter, r *http.Request) {
	p, err := s.photos.Get(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d := toPhotoDTO(p)
	if d.Albums, err = s.photos.AlbumsOf(r.Context(), currentUser(r), p.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// handleThumbnail serves a thumbnail. Clients add ?v=<thumb_version>: such
// URLs never change content, so they are cached for good.
func (s *Server) handleThumbnail(w http.ResponseWriter, r *http.Request) {
	size := r.URL.Query().Get("size")
	f, mime, p, err := s.photos.Thumbnail(r.Context(), currentUser(r), r.PathValue("id"), size)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if v := r.URL.Query().Get("v"); v != "" && v == strconv.FormatInt(p.ThumbVersion, 10) {
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	h.Set("ETag", `"t`+strconv.FormatInt(p.ThumbVersion, 10)+`-`+size+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
}

// handleUploadFolder returns (creating it) the folder for photos:
// /Photos/<year>/<month> of ?month=2026-11 (the mobile app's backup files
// photos by the month they were taken), or of now.
func (s *Server) handleUploadFolder(w http.ResponseWriter, r *http.Request) {
	t := time.Now()
	if m := r.URL.Query().Get("month"); m != "" {
		var err error
		if t, err = time.Parse("2006-01", m); err != nil || t.Year() < 1900 || t.Year() > 9999 {
			s.fail(w, r, &apperr.Error{Code: "bad_request", Field: "month", Msg: `month must be like "2026-11"`})
			return
		}
	}
	n, err := s.photos.UploadFolder(r.Context(), currentUser(r), t)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toNodeDTO(n))
}

// POST /api/v1/photos/known {"sha256": ["hex", ...]}: which of these
// contents the user already has, anywhere in their files or the trash. The
// mobile app's photo backup uploads only the others.
func (s *Server) handleKnownPhotos(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SHA256 []string `json:"sha256"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.SHA256) > files.MaxKnownHashes {
		s.fail(w, r, files.ErrTooManyHashes)
		return
	}
	hashes := make([][]byte, len(req.SHA256))
	for i, h := range req.SHA256 {
		var err error
		if hashes[i], err = hex.DecodeString(h); err != nil {
			s.fail(w, r, &apperr.Error{Code: "bad_request", Field: "sha256", Msg: "hashes must be SHA-256, hex"})
			return
		}
	}
	known, err := s.files.KnownHashes(r.Context(), currentUser(r), hashes)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]string, len(known))
	for i, h := range known {
		out[i] = hex.EncodeToString(h)
	}
	writeJSON(w, http.StatusOK, map[string]any{"known": out})
}

type albumDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Count     int       `json:"count"`
	CoverID   *string   `json:"cover_id"`
	Sort      string    `json:"sort"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func toAlbumDTO(a photos.Album) albumDTO {
	d := albumDTO{ID: a.ID, Name: a.Name, Count: a.Count, Sort: a.Sort, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt}
	if a.CoverID != "" {
		d.CoverID = &a.CoverID
	}
	return d
}

func (s *Server) handleListAlbums(w http.ResponseWriter, r *http.Request) {
	list, err := s.photos.Albums(r.Context(), currentUser(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]albumDTO, len(list))
	for i, a := range list {
		out[i] = toAlbumDTO(a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": out})
}

func (s *Server) handleCreateAlbum(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := s.photos.CreateAlbum(r.Context(), currentUser(r), req.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toAlbumDTO(a))
}

func (s *Server) handleGetAlbum(w http.ResponseWriter, r *http.Request) {
	a, err := s.photos.Album(r.Context(), currentUser(r), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAlbumDTO(a))
}

func (s *Server) handleUpdateAlbum(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    *string `json:"name"`
		CoverID *string `json:"cover_id"`
		Sort    *string `json:"sort"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := s.photos.UpdateAlbum(r.Context(), currentUser(r), r.PathValue("id"), photos.AlbumChanges{Name: req.Name, CoverID: req.CoverID, Sort: req.Sort})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toAlbumDTO(a))
}

func (s *Server) handleDeleteAlbum(w http.ResponseWriter, r *http.Request) {
	if err := s.photos.DeleteAlbum(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) albumItems(add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IDs []string `json:"ids"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		change := s.photos.RemoveFromAlbum
		if add {
			change = s.photos.AddToAlbum
		}
		a, err := change(r.Context(), currentUser(r), r.PathValue("id"), req.IDs)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, toAlbumDTO(a))
	}
}
