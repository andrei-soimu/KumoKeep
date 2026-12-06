package httpserver

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/geostrip"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
)

// Album links and zip downloads for visitors. An album link shows the album
// as it is now; only its photos are reachable, by ID, each checked to be in
// it. Where they were taken and the camera are left out, as for files.

// publicPhotoDTO is a photo as a visitor sees it: no path, place or camera.
type publicPhotoDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Mime         string `json:"mime"`
	Size         int64  `json:"size"`
	TakenAt      string `json:"taken_at"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	State        string `json:"state"`
	ThumbVersion int64  `json:"thumb_version"`
}

func toPublicPhoto(p photos.Photo) publicPhotoDTO {
	return publicPhotoDTO{
		ID: p.ID, Name: path.Base(p.Path), Kind: p.Kind, Mime: p.Mime, Size: p.Size, TakenAt: takenAt(p),
		Width: p.Width, Height: p.Height, DurationMs: p.DurationMs, State: p.State, ThumbVersion: p.ThumbVersion,
	}
}

// albumShare opens an album link the visitor may use.
func (s *Server) albumShare(w http.ResponseWriter, r *http.Request) (files.PublicShare, bool) {
	ps, ok := s.requireShareAccess(w, r)
	if !ok {
		return ps, false
	}
	if ps.Album() == "" {
		s.fail(w, r, files.ErrNotFound)
		return ps, false
	}
	return ps, true
}

// GET /api/v1/public/shares/{token}/photos?cursor=: the album's photos in
// its order.
func (s *Server) handlePublicAlbumPhotos(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.albumShare(w, r)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := s.photos.Timeline(r.Context(), ps.UserID, photos.TimelineOptions{
		Album: ps.Album(), Cursor: r.URL.Query().Get("cursor"), Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]publicPhotoDTO, len(page.Photos))
	for i, p := range page.Photos {
		out[i] = toPublicPhoto(p)
	}
	var next *string
	if page.Next != "" {
		next = &page.Next
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": out, "next": next})
}

// GET /api/v1/public/shares/{token}/photos/{id}/thumbnail?size=s|l&v=
func (s *Server) handlePublicAlbumThumbnail(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.albumShare(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := s.photos.AlbumPhoto(r.Context(), ps.UserID, ps.Album(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	size := r.URL.Query().Get("size")
	f, mt, p, err := s.photos.Thumbnail(r.Context(), ps.UserID, id, size)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", mt)
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// Not for good: the photo may leave the album or the link be revoked.
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", `"t`+strconv.FormatInt(p.ThumbVersion, 10)+`-`+size+`"`)
	http.ServeContent(w, r, "", time.Time{}, f)
}

// GET /api/v1/public/shares/{token}/photos/{id}/content[?download=1]: the
// photo or video (to play, or with download=1 to save, which is counted).
func (s *Server) handlePublicAlbumContent(w http.ResponseWriter, r *http.Request) {
	ps, ok := s.albumShare(w, r)
	if !ok {
		return
	}
	p, err := s.photos.AlbumPhoto(r.Context(), ps.UserID, ps.Album(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, n, err := s.files.Open(r.Context(), ps.UserID, p.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
		if r.Method == http.MethodGet && r.Header.Get("Range") == "" {
			s.files.CountShareDownload(r.Context(), ps)
		}
	}
	h := w.Header()
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": n.Name}))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-cache")
	mt := n.Mime
	if mt == "" {
		mt = "application/octet-stream"
	}
	h.Set("Content-Type", mt)
	h.Set("X-Content-Type-Options", "nosniff")
	var body io.ReadSeeker = f
	if patches := geostrip.Patches(f, n.Size); len(patches) > 0 {
		body = geostrip.NewReader(f, patches)
	}
	http.ServeContent(w, r, "", time.UnixMilli(n.MtimeMs), body)
}

// maxZipSelection caps the photos picked for one zip.
const maxZipSelection = 5000

// GET  /api/v1/public/shares/{token}/zip[?path=/sub]: everything in an album
// or (sub)folder, as a zip.
// POST /api/v1/public/shares/{token}/zip (form: ids=…&ids=…&access=…): some
// of an album's photos; a form so the browser saves the stream itself.
func (s *Server) handlePublicShareZip(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			s.fail(w, r, &apperr.Error{Code: "bad_request", Msg: "invalid form"})
			return
		}
	}
	ps, ok := s.requireShareAccess(w, r)
	if !ok {
		return
	}
	var (
		name    string
		entries []zipEntry
	)
	ctx := r.Context()
	if ps.Album() != "" {
		a, err := s.photos.Album(ctx, ps.UserID, ps.Album())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		name = a.Name
		var list []photos.Photo
		if r.Method == http.MethodPost {
			ids := r.PostForm["ids"]
			if len(ids) == 0 || len(ids) > maxZipSelection {
				s.fail(w, r, &apperr.Error{Code: "bad_request", Field: "ids", Msg: fmt.Sprintf("pick 1 to %d photos", maxZipSelection)})
				return
			}
			seen := map[string]bool{}
			for _, id := range ids {
				if seen[id] {
					continue
				}
				seen[id] = true
				p, err := s.photos.AlbumPhoto(ctx, ps.UserID, ps.Album(), id)
				if errors.Is(err, photos.ErrNotAPhoto) {
					continue // left the album meanwhile
				}
				if err != nil {
					s.fail(w, r, err)
					return
				}
				list = append(list, p)
			}
		} else {
			cursor := ""
			for {
				page, err := s.photos.Timeline(ctx, ps.UserID, photos.TimelineOptions{Album: ps.Album(), Cursor: cursor, Limit: 500})
				if err != nil {
					s.fail(w, r, err)
					return
				}
				list = append(list, page.Photos...)
				if cursor = page.Next; cursor == "" {
					break
				}
			}
		}
		for _, p := range list {
			entries = append(entries, zipEntry{name: path.Base(p.Path), id: p.ID})
		}
	} else {
		if r.Method == http.MethodPost {
			s.fail(w, r, files.ErrNotFound)
			return
		}
		dir, err := s.files.ShareResolve(ctx, ps, r.URL.Query().Get("path"))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !dir.IsDir() {
			s.fail(w, r, files.ErrNotADirectory)
			return
		}
		name = dir.Name
		dir.Path = "/" // paths in the zip start inside it
		all, err := s.files.Subtree(ctx, ps.UserID, dir)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		for _, n := range all {
			if !n.IsDir() {
				entries = append(entries, zipEntry{name: strings.TrimPrefix(n.Path, "/"), id: n.ID})
			}
		}
	}
	s.files.CountShareDownload(ctx, ps)
	s.writeZip(w, r, ps.UserID, name, entries)
}

type zipEntry struct {
	name string // path inside the zip
	id   string // the file
}

// storedTypes are already compressed: deflating them only costs time.
func stored(mt string) bool {
	return strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "audio/") ||
		mt == "application/zip" || mt == "application/gzip" || mt == "application/pdf"
}

// writeZip streams the files as a zip (no temporary copy), each with where
// it was taken left out. A file that went away meanwhile is skipped; an
// error halfway leaves a truncated zip, as the status is already sent.
func (s *Server) writeZip(w http.ResponseWriter, r *http.Request, userID, name string, entries []zipEntry) {
	if name == "" || name == "/" {
		name = "download"
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	zw := zip.NewWriter(w)
	used := map[string]bool{}
	for _, e := range entries {
		if r.Context().Err() != nil {
			return
		}
		if err := s.addToZip(r, zw, userID, uniqueName(used, e.name), e.id); err != nil {
			if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrNotAFile) || errors.Is(err, os.ErrNotExist) {
				continue
			}
			s.log.Warn("zip download stopped", "err", err)
			return
		}
	}
	if err := zw.Close(); err != nil {
		s.log.Warn("zip download stopped", "err", err)
	}
}

func (s *Server) addToZip(r *http.Request, zw *zip.Writer, userID, name, id string) error {
	f, n, err := s.files.Open(r.Context(), userID, id)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.UnixMilli(n.MtimeMs)}
	if stored(n.Mime) {
		hdr.Method = zip.Store
	}
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	var body io.Reader = f
	if patches := geostrip.Patches(f, n.Size); len(patches) > 0 {
		gr := geostrip.NewReader(f, patches)
		if _, err := gr.Seek(0, io.SeekStart); err != nil {
			return err
		}
		body = gr
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err = io.Copy(out, body)
	return err
}

// uniqueName makes "a.jpg" "a (2).jpg" when a.jpg is already in the zip
// (case ignored, as on the systems that unzip it).
func uniqueName(used map[string]bool, name string) string {
	try := name
	ext := path.Ext(name)
	if strings.Contains(path.Base(name), ".") && path.Base(name) == ext { // ".hidden"
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for i := 2; used[strings.ToLower(try)]; i++ {
		try = fmt.Sprintf("%s (%d)%s", stem, i, ext)
	}
	used[strings.ToLower(try)] = true
	return try
}
