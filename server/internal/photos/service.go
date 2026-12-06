// Package photos is the Photos app over each user's /Photos folder: an index
// of images and videos (date taken, size, camera, place), thumbnails, a
// timeline and albums.
//
// Photos are ordinary files, uploaded or synced any way. The index follows
// them like the notes index does (see internal/notes): when the change
// journal moved on, the /Photos subtree is listed and new or changed media
// get a background job that reads their metadata and makes thumbnails. The
// files service's change events trigger this soon after every change, and
// every read catches up first.
//
// Thumbnails live in <data>/cache/thumbnails/<user>/<node>/{s,l}.{webp,jpg};
// they can be deleted at any time and are made again.
package photos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/jobs"
)

const (
	// Folder is the photos folder in every user's files. Never translated.
	Folder = "/Photos"
	// JobKind processes one photo: metadata and thumbnails.
	JobKind     = "photo"
	indexFormat = 1
	// settle groups a burst of changes (an upload of many photos) into one
	// catch-up.
	settle   = 2 * time.Second
	maxPage  = 500
	pageSize = 200
)

var (
	ErrNotAPhoto        = apperr.New("not_a_photo", "this file isn't a photo or video in the Photos folder")
	ErrThumbnailPending = apperr.New("thumbnail_pending", "the thumbnail isn't ready yet")
	ErrInvalidCursor    = apperr.New("invalid_cursor", "invalid timeline cursor")
	ErrAlbumAndNoAlbum  = apperr.New("bad_request", "album and no_album can't be used together")
)

type Service struct {
	db       *sql.DB
	files    *files.Service
	jobs     *jobs.Queue
	tools    Tools
	cacheDir string
	log      *slog.Logger

	locks  sync.Map // user id → *sync.Mutex
	timers sync.Map // user id → *time.Timer
	ctx    context.Context
}

// NewService registers the photo job and follows file changes. Call Start
// once the job queue runs.
func NewService(db *sql.DB, filesSvc *files.Service, q *jobs.Queue, tools Tools, dataDir string, log *slog.Logger) *Service {
	s := &Service{
		db: db, files: filesSvc, jobs: q, tools: tools, log: log, ctx: context.Background(),
		cacheDir: filepath.Join(dataDir, "cache", "thumbnails"),
	}
	q.Handle(JobKind, s.process)
	filesSvc.Events.Listen(s.changed)
	return s
}

// Start catches every user's index up, and queues photos left pending
// without a job (a dropped job, a restored database).
func (s *Service) Start(ctx context.Context) error {
	s.ctx = ctx
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM users`)
	if err != nil {
		return err
	}
	var users []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		users = append(users, id)
	}
	rows.Close()
	for _, u := range users {
		if err := s.catchUp(ctx, u); err != nil {
			s.log.Error("photos: catching up failed", "user", u, "err", err)
		}
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO jobs (kind, user_id, key, run_at, created_at)
		SELECT ?, p.user_id, p.node_id, ?, ? FROM photos p
		WHERE p.state = 'pending' AND NOT EXISTS (SELECT 1 FROM jobs j WHERE j.kind = ? AND j.key = p.node_id)`,
		JobKind, time.Now().UnixMilli(), time.Now().UnixMilli(), JobKind)
	return err
}

// changed is called after any change to a user's files.
func (s *Service) changed(userID string) {
	t := time.AfterFunc(settle, func() {
		s.timers.Delete(userID)
		if err := s.catchUp(s.ctx, userID); err != nil && s.ctx.Err() == nil {
			s.log.Error("photos: catching up failed", "user", userID, "err", err)
		}
	})
	if old, loaded := s.timers.Swap(userID, t); loaded {
		old.(*time.Timer).Stop()
	}
}

func (s *Service) lock(userID string) func() {
	m, _ := s.locks.LoadOrStore(userID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// relPath returns p relative to /Photos, if it is inside and visible.
func relPath(p string) (string, bool) {
	rel, ok := strings.CutPrefix(p, Folder+"/")
	if !ok || rel == "" {
		return "", false
	}
	for part := range strings.SplitSeq(rel, "/") {
		if strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	return rel, true
}

func (s *Service) catchUp(ctx context.Context, userID string) error {
	unlock := s.lock(userID)
	defer unlock()
	cur, err := s.files.CurrentCursor(ctx, userID)
	if err != nil {
		return err
	}
	var have, format int64
	err = s.db.QueryRowContext(ctx, `SELECT cursor, format FROM photos_index WHERE user_id = ?`, userID).Scan(&have, &format)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		have = -1
	case err != nil:
		return err
	}
	if have == cur && format == indexFormat {
		return nil
	}
	if err := s.reconcile(ctx, userID); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO photos_index (user_id, cursor, format) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET cursor = excluded.cursor, format = excluded.format`, userID, cur, indexFormat)
	return err
}

type indexed struct {
	version int64
	path    string
}

// reconcile makes the index match the media files under /Photos.
func (s *Service) reconcile(ctx context.Context, userID string) error {
	want := map[string]files.Node{}
	root, err := s.files.Resolve(ctx, userID, Folder)
	switch {
	case errors.Is(err, files.ErrNotFound):
	case err != nil:
		return err
	case root.IsDir():
		nodes, err := s.files.Subtree(ctx, userID, root)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if _, ok := relPath(n.Path); ok && !n.IsDir() {
				if _, _, ok := mediaOf(n.Name); ok {
					want[n.ID] = n
				}
			}
		}
	}
	have := map[string]indexed{}
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, version, path FROM photos WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var ix indexed
		if err := rows.Scan(&id, &ix.version, &ix.path); err != nil {
			rows.Close()
			return err
		}
		have[id] = ix
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	var gone, process []string
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id := range have {
		if _, ok := want[id]; !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM photos WHERE node_id = ?`, id); err != nil {
				return err
			}
			gone = append(gone, id)
		}
	}
	for id, n := range want {
		rel, _ := relPath(n.Path)
		kind, mime, _ := mediaOf(n.Name)
		ix, ok := have[id]
		switch {
		case !ok:
			_, err = tx.ExecContext(ctx, `
				INSERT INTO photos (node_id, user_id, path, kind, mime, size, version, taken_ms)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, userID, rel, kind, mime, n.Size, n.Version, n.MtimeMs)
			process = append(process, id)
		case ix.version != n.Version:
			_, err = tx.ExecContext(ctx, `
				UPDATE photos SET path = ?, kind = ?, mime = ?, size = ?, version = ?, state = 'pending'
				WHERE node_id = ?`, rel, kind, mime, n.Size, n.Version, id)
			process = append(process, id)
		case ix.path != rel:
			_, err = tx.ExecContext(ctx, `UPDATE photos SET path = ?, kind = ?, mime = ? WHERE node_id = ?`, rel, kind, mime, id)
		}
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range gone {
		s.jobs.Cancel(ctx, JobKind, id)
		os.RemoveAll(s.thumbDir(userID, id))
	}
	for _, id := range process {
		if err := s.jobs.Enqueue(ctx, JobKind, userID, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) thumbDir(userID, nodeID string) string {
	return filepath.Join(s.cacheDir, userID, nodeID)
}

// process reads a photo's metadata and makes its thumbnails.
func (s *Service) process(ctx context.Context, j jobs.Job) error {
	f, n, err := s.files.Open(ctx, j.UserID, j.Key)
	if errors.Is(err, files.ErrNotFound) || errors.Is(err, files.ErrNotAFile) {
		return nil // gone: the next catch-up drops it
	}
	if err != nil {
		return err
	}
	defer f.Close()
	kind, _, ok := mediaOf(n.Name)
	if !ok {
		return nil
	}

	var m metadata
	if kind == "image" {
		m = imageMeta(f)
		if m.Width == 0 {
			m.Width, m.Height = imageSize(f)
			if m.Sideways {
				m.Width, m.Height = m.Height, m.Width
			}
		}
	} else {
		m = videoMeta(ctx, s.tools.FFprobe, f)
	}

	state, format := "ready", ""
	tmp, err := os.MkdirTemp(ensureDir(filepath.Join(s.cacheDir, j.UserID)), ".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	format, err = s.tools.makeThumbnails(ctx, f, kind, tmp)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, errNoThumbnail):
		state, format = "failed", ""
	case err != nil:
		s.log.Info("photos: no thumbnail", "user", j.UserID, "path", n.Path, "err", err)
		state, format = "failed", ""
	default:
		os.Remove(filepath.Join(tmp, "frame.jpg"))
		final := s.thumbDir(j.UserID, j.Key)
		os.RemoveAll(final)
		if err := os.Rename(tmp, final); err != nil {
			return err
		}
	}

	taken, local := n.MtimeMs, false
	if !m.Taken.IsZero() {
		taken, local = m.Taken.UnixMilli(), m.TakenLocal
	}
	var lat, lon sql.NullFloat64
	if m.Lat != nil {
		lat, lon = sql.NullFloat64{Float64: *m.Lat, Valid: true}, sql.NullFloat64{Float64: *m.Lon, Valid: true}
	}
	var thumbVersion int64 // 0: no thumbnail
	if format != "" {
		thumbVersion = n.Version
	}
	// Ready only if the index still expects this version; a newer one has
	// its own job queued.
	_, err = s.db.ExecContext(ctx, `
		UPDATE photos SET taken_ms = ?, taken_local = ?, width = ?, height = ?, duration_ms = ?, camera = ?, latitude = ?, longitude = ?,
			thumb_format = ?, thumb_version = ?,
			state = CASE WHEN version = ? THEN ? ELSE state END
		WHERE node_id = ? AND user_id = ?`,
		taken, local, m.Width, m.Height, m.DurationMs, m.Camera, lat, lon, format, thumbVersion, n.Version, state, j.Key, j.UserID)
	return err
}

func ensureDir(dir string) string {
	os.MkdirAll(dir, 0o700)
	return dir
}

// Photo is an indexed photo or video.
type Photo struct {
	ID           string
	Path         string // relative to /Photos
	Kind         string // image or video
	Mime         string
	Size         int64
	Version      int64
	Taken        time.Time
	TakenLocal   bool // Taken is a wall-clock time with no zone, stored as UTC
	Width        int
	Height       int
	DurationMs   int64
	Camera       string
	Lat, Lon     *float64
	State        string // pending, ready or failed
	ThumbVersion int64  // 0: no thumbnail yet
	thumbFormat  string
}

const photoColumns = `p.node_id, p.path, p.kind, p.mime, p.size, p.version, p.taken_ms, p.taken_local, p.width, p.height,
	p.duration_ms, p.camera, p.latitude, p.longitude, p.state, p.thumb_version, p.thumb_format`

func scanPhoto(row interface{ Scan(...any) error }) (Photo, error) {
	var p Photo
	var taken int64
	var lat, lon sql.NullFloat64
	err := row.Scan(&p.ID, &p.Path, &p.Kind, &p.Mime, &p.Size, &p.Version, &taken, &p.TakenLocal, &p.Width, &p.Height,
		&p.DurationMs, &p.Camera, &lat, &lon, &p.State, &p.ThumbVersion, &p.thumbFormat)
	p.Taken = time.UnixMilli(taken).UTC()
	if lat.Valid && lon.Valid {
		p.Lat, p.Lon = &lat.Float64, &lon.Float64
	}
	return p, err
}

// TimelineOptions selects a page of the timeline.
type TimelineOptions struct {
	Album   string // only this album's photos, in the album's order
	NoAlbum bool   // only photos in no album
	Cursor  string // from the previous page; '' for the newest
	Limit   int
}

// Page is a page of photos, newest first.
type Page struct {
	Photos     []Photo
	Next       string // '' at the end
	Processing int    // photos still waiting for metadata and thumbnails
}

func encodeCursor(p Photo) string { return strconv.FormatInt(p.Taken.UnixMilli(), 10) + "." + p.ID }

func decodeCursor(c string) (int64, string, error) {
	ms, id, ok := strings.Cut(c, ".")
	n, err := strconv.ParseInt(ms, 10, 64)
	if !ok || err != nil || id == "" {
		return 0, "", ErrInvalidCursor
	}
	return n, id, nil
}

// Timeline returns photos by date taken, newest first.
func (s *Service) Timeline(ctx context.Context, userID string, opt TimelineOptions) (Page, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return Page{}, err
	}
	if opt.Album != "" && opt.NoAlbum {
		return Page{}, ErrAlbumAndNoAlbum
	}
	limit := opt.Limit
	if limit <= 0 || limit > maxPage {
		limit = pageSize
	}
	q := `SELECT ` + photoColumns + ` FROM photos p`
	args := []any{}
	byPosition := false // an album in the order its photos were added
	if opt.Album != "" {
		album, err := s.album(ctx, userID, opt.Album)
		if err != nil {
			return Page{}, err
		}
		byPosition = album.Sort == SortAdded
		q += ` JOIN album_items a ON a.node_id = p.node_id AND a.album_id = ?`
		args = append(args, opt.Album)
	}
	q += ` WHERE p.user_id = ?`
	args = append(args, userID)
	if opt.NoAlbum {
		q += ` AND NOT EXISTS (SELECT 1 FROM album_items i WHERE i.node_id = p.node_id)`
	}
	if opt.Cursor != "" {
		ms, id, err := decodeCursor(opt.Cursor)
		if err != nil {
			return Page{}, err
		}
		if byPosition {
			q += ` AND (a.position > ? OR (a.position = ? AND p.node_id > ?))`
		} else {
			q += ` AND (p.taken_ms < ? OR (p.taken_ms = ? AND p.node_id < ?))`
		}
		args = append(args, ms, ms, id)
	}
	if byPosition {
		q += fmt.Sprintf(` ORDER BY a.position, p.node_id LIMIT %d`, limit+1)
	} else {
		q += fmt.Sprintf(` ORDER BY p.taken_ms DESC, p.node_id DESC LIMIT %d`, limit+1)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	page := Page{Photos: []Photo{}}
	for rows.Next() {
		p, err := scanPhoto(rows)
		if err != nil {
			return Page{}, err
		}
		page.Photos = append(page.Photos, p)
	}
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	if len(page.Photos) > limit {
		page.Photos = page.Photos[:limit]
		last := page.Photos[limit-1]
		page.Next = encodeCursor(last)
		if byPosition { // the same form, with the position for the time
			var pos int64
			if err := s.db.QueryRowContext(ctx, `SELECT position FROM album_items WHERE album_id = ? AND node_id = ?`,
				opt.Album, last.ID).Scan(&pos); err != nil {
				return Page{}, err
			}
			page.Next = strconv.FormatInt(pos, 10) + "." + last.ID
		}
	}
	page.Processing, err = s.jobs.Pending(ctx, JobKind, userID)
	return page, err
}

// Get returns one photo.
func (s *Service) Get(ctx context.Context, userID, id string) (Photo, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return Photo{}, err
	}
	p, err := scanPhoto(s.db.QueryRowContext(ctx, `SELECT `+photoColumns+` FROM photos p WHERE p.node_id = ? AND p.user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return Photo{}, ErrNotAPhoto
	}
	return p, err
}

// Thumbnail opens a photo's thumbnail ("s" or "l").
func (s *Service) Thumbnail(ctx context.Context, userID, id, size string) (io.ReadSeekCloser, string, Photo, error) {
	if _, ok := sizes[size]; !ok {
		size = "s"
	}
	p, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, "", Photo{}, err
	}
	if p.ThumbVersion == 0 || p.thumbFormat == "" {
		return nil, "", p, ErrThumbnailPending
	}
	ext, mime := ".jpg", "image/jpeg"
	if p.thumbFormat == "webp" {
		ext, mime = ".webp", "image/webp"
	}
	f, err := os.Open(filepath.Join(s.thumbDir(userID, id), size+ext))
	if errors.Is(err, os.ErrNotExist) {
		// The cache was cleared: make them again.
		s.db.ExecContext(ctx, `UPDATE photos SET thumb_version = 0, thumb_format = '' WHERE node_id = ?`, id)
		s.jobs.Enqueue(ctx, JobKind, userID, id)
		return nil, "", p, ErrThumbnailPending
	}
	return f, mime, p, err
}

// UploadFolder returns /Photos/<year>/<month> for t, creating it.
func (s *Service) UploadFolder(ctx context.Context, userID string, t time.Time) (files.Node, error) {
	dir, err := s.files.Root(ctx, userID)
	if err != nil {
		return files.Node{}, err
	}
	for _, name := range []string{strings.TrimPrefix(Folder, "/"), t.Format("2006"), t.Format("01")} {
		p := path.Join(dir.Path, name)
		next, err := s.files.Resolve(ctx, userID, p)
		if errors.Is(err, files.ErrNotFound) {
			next, err = s.files.Mkdir(ctx, userID, dir.ID, name)
			if errors.Is(err, files.ErrNameTaken) {
				next, err = s.files.Resolve(ctx, userID, p)
			}
		}
		if err != nil {
			return files.Node{}, err
		}
		if !next.IsDir() {
			return files.Node{}, files.ErrNotADirectory
		}
		dir = next
	}
	return dir, nil
}
