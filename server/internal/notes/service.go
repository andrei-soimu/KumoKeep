// Package notes is the Notes app over each user's /Notes folder: an index
// for listing and full-text search, and reading, creating and saving notes.
//
// A note is a Markdown file (.md, .markdown) under /Notes; its folders are
// notebooks. Folders and files whose names start with "." are left out
// (editor settings like .obsidian). The files are the truth: they can change
// through the web app, WebDAV, the sync clients or on disk, and the index
// follows them.
//
// The index is brought up to date before every read. The user's position in
// the change journal is stored with it; when the journal has moved on, the
// /Notes subtree is listed (one query) and only notes whose version or path
// changed are read again. A folder rename, a move out of /Notes or a trash
// therefore needs no special handling, and a pruned journal doesn't matter.
package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

const (
	// Folder is the notes folder in every user's files. Never translated.
	Folder = "/Notes"
	// MaxIndexBytes is how much of a note is read for search.
	MaxIndexBytes = 1 << 20
	// MaxNoteBytes is the largest note the API reads or writes.
	MaxNoteBytes = 8 << 20
	// AttachmentsFolder holds a notebook's images; it isn't listed as a
	// notebook itself.
	AttachmentsFolder = "attachments"
	maxListed         = 2000
	// indexFormat changes when what the index stores changes; every user's
	// index is then rebuilt on their next read.
	indexFormat = 3 // 2: snippets read tables as text; 3: links between notes
	maxHits     = 100
)

var (
	ErrNotANote        = apperr.New("not_a_note", "this file isn't a note: notes are .md files in the Notes folder")
	ErrNoteTooLarge    = apperr.New("note_too_large", "the note is too large for the editor") // params: max_bytes
	ErrInvalidTitle    = &apperr.Error{Code: "invalid_title", Field: "title", Msg: "a note needs a title of at most 200 characters"}
	ErrInvalidNotebook = &apperr.Error{Code: "invalid_notebook", Field: "notebook",
		Msg: "a notebook is a folder path inside Notes, like Work/2026, without names starting with '.'"}
)

type Service struct {
	db    *sql.DB
	files *files.Service
	log   *slog.Logger
	locks sync.Map // user id → *sync.Mutex
}

func NewService(db *sql.DB, filesSvc *files.Service, log *slog.Logger) *Service {
	return &Service{db: db, files: filesSvc, log: log}
}

// Note is an indexed note.
type Note struct {
	ID       string
	Path     string // relative to /Notes
	Notebook string // its folder, relative to /Notes; '' at the top
	Title    string
	Tags     []string
	Snippet  string
	Size     int64
	MtimeMs  int64
	Version  int64
}

// Segment is part of a search match; Hit marks the words that matched.
type Segment struct {
	Text string
	Hit  bool
}

type Hit struct {
	Note
	Match []Segment
}

// IsNoteName reports whether a file name is a note's.
func IsNoteName(name string) bool {
	ext := strings.ToLower(extOf(name))
	return (ext == ".md" || ext == ".markdown") && len(name) > len(ext)
}

// relPath returns p relative to /Notes, and whether it is inside it and
// visible (no part starting with ".").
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

func notebookOf(rel string) string {
	if d := path.Dir(rel); d != "." {
		return d
	}
	return ""
}

func (s *Service) lock(userID string) func() {
	m, _ := s.locks.LoadOrStore(userID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// catchUp brings the user's index up to date with their files.
func (s *Service) catchUp(ctx context.Context, userID string) error {
	unlock := s.lock(userID)
	defer unlock()
	cur, err := s.files.CurrentCursor(ctx, userID)
	if err != nil {
		return err
	}
	var have, format int64
	err = s.db.QueryRowContext(ctx, `SELECT cursor, format FROM notes_index WHERE user_id = ?`, userID).Scan(&have, &format)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		have = -1
	case err != nil:
		return err
	}
	if have == cur && format == indexFormat {
		return nil
	}
	if format != indexFormat {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM notes WHERE user_id = ?`, userID); err != nil {
			return err
		}
	}
	// Anything after cur is picked up by the next catch-up.
	if err := s.reconcile(ctx, userID); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO notes_index (user_id, cursor, format) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET cursor = excluded.cursor, format = excluded.format`, userID, cur, indexFormat)
	return err
}

type indexed struct {
	version int64
	path    string
}

type pending struct {
	node files.Node
	rel  string
	p    parsed
}

// reconcile makes the index match the files under /Notes.
func (s *Service) reconcile(ctx context.Context, userID string) error {
	want := map[string]files.Node{}
	var folders []string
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
			rel, ok := relPath(n.Path)
			if !ok {
				continue
			}
			if n.IsDir() {
				if !strings.EqualFold(n.Name, AttachmentsFolder) {
					folders = append(folders, rel)
				}
			} else if IsNoteName(n.Name) {
				want[n.ID] = n
			}
		}
	}

	have := map[string]indexed{}
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, version, path FROM notes WHERE user_id = ?`, userID)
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

	var todo []pending
	for id, n := range want {
		rel, _ := relPath(n.Path)
		if ix, ok := have[id]; ok && ix.version == n.Version && ix.path == rel {
			continue
		}
		content, err := s.read(ctx, userID, id, MaxIndexBytes)
		if err != nil {
			s.log.Warn("notes: can't read note to index it", "user", userID, "path", n.Path, "err", err)
			continue // gone meanwhile: the next catch-up sees it
		}
		todo = append(todo, pending{node: n, rel: rel, p: parse(n.Name, content)})
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id := range have {
		if _, ok := want[id]; !ok {
			if _, err := tx.ExecContext(ctx, `DELETE FROM notes WHERE node_id = ?`, id); err != nil {
				return err
			}
		}
	}
	for _, t := range todo {
		if err := upsert(ctx, tx, userID, t); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_folders WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, f := range folders {
		if _, err := tx.ExecContext(ctx, `INSERT INTO note_folders (user_id, path) VALUES (?, ?)`, userID, f); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func upsert(ctx context.Context, tx *sql.Tx, userID string, t pending) error {
	n := t.node
	var rowid int64
	err := tx.QueryRowContext(ctx, `
		INSERT INTO notes (node_id, user_id, path, notebook, title, snippet, size, mtime_ms, version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (node_id) DO UPDATE SET path = excluded.path, notebook = excluded.notebook,
			title = excluded.title, snippet = excluded.snippet, size = excluded.size,
			mtime_ms = excluded.mtime_ms, version = excluded.version
		RETURNING rowid`,
		n.ID, userID, t.rel, notebookOf(t.rel), t.p.Title, t.p.Snippet, n.Size, n.MtimeMs, n.Version).Scan(&rowid)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM notes_fts WHERE rowid = ?`, rowid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO notes_fts (rowid, title, tags, body) VALUES (?, ?, ?, ?)`,
		rowid, t.p.Title, strings.Join(t.p.Tags, " "), stripMarks(t.p.Text)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_tags WHERE node_id = ?`, n.ID); err != nil {
		return err
	}
	for _, tag := range t.p.Tags {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO note_tags (node_id, user_id, tag) VALUES (?, ?, ?)`,
			n.ID, userID, tag); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM note_links WHERE node_id = ?`, n.ID); err != nil {
		return err
	}
	for _, k := range linkKeys(t.p.Body, t.rel) {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO note_links (node_id, user_id, target) VALUES (?, ?, ?)`,
			n.ID, userID, k); err != nil {
			return err
		}
	}
	return nil
}

// stripMarks removes the characters used to mark search hits.
func stripMarks(s string) string {
	return strings.NewReplacer(markOpen, " ", markClose, " ").Replace(s)
}

// read returns up to limit bytes of a file.
func (s *Service) read(ctx context.Context, userID, id string, limit int64) ([]byte, error) {
	f, _, err := s.files.Open(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

const noteColumns = `n.node_id, n.path, n.notebook, n.title, n.snippet, n.size, n.mtime_ms, n.version,
	COALESCE((SELECT group_concat(tag, char(31)) FROM note_tags t WHERE t.node_id = n.node_id), '')`

func scanNote(row interface{ Scan(...any) error }, extra ...any) (Note, error) {
	var n Note
	var tags string
	err := row.Scan(append([]any{&n.ID, &n.Path, &n.Notebook, &n.Title, &n.Snippet, &n.Size, &n.MtimeMs, &n.Version, &tags}, extra...)...)
	if tags != "" {
		n.Tags = strings.Split(tags, "\x1f")
		slices.SortFunc(n.Tags, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	}
	return n, err
}

// ListOptions filters List. Notebook includes its subfolders.
type ListOptions struct {
	Notebook string
	Tag      string
}

// List returns the user's notes, most recently changed first.
func (s *Service) List(ctx context.Context, userID string, opt ListOptions) ([]Note, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return nil, err
	}
	q := `SELECT ` + noteColumns + ` FROM notes n WHERE n.user_id = ?`
	args := []any{userID}
	if opt.Notebook != "" {
		q += ` AND (n.notebook = ? OR substr(n.notebook, 1, ?) = ?)`
		args = append(args, opt.Notebook, len(opt.Notebook)+1, opt.Notebook+"/")
	}
	if opt.Tag != "" {
		q += ` AND EXISTS (SELECT 1 FROM note_tags t WHERE t.node_id = n.node_id AND t.tag = ?)`
		args = append(args, opt.Tag)
	}
	q += fmt.Sprintf(` ORDER BY n.mtime_ms DESC, n.path LIMIT %d`, maxListed)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

const (
	markOpen  = "\x02"
	markClose = "\x03"
)

// matchQuery turns what the user typed into an FTS5 query: every word must
// appear, as a word or the start of one. Nothing they type is FTS syntax.
func matchQuery(q string) string {
	var terms []string
	for _, w := range strings.Fields(q) {
		w = strings.Trim(w, `"*^():`)
		if w == "" {
			continue
		}
		terms = append(terms, `"`+strings.ReplaceAll(w, `"`, `""`)+`"*`)
		if len(terms) == 10 {
			break
		}
	}
	return strings.Join(terms, " ")
}

// Search finds notes containing every word of q (accents ignored), best
// matches first: title hits count most, then tags, then text.
func (s *Service) Search(ctx context.Context, userID, q string, opt ListOptions) ([]Hit, error) {
	match := matchQuery(q)
	if match == "" {
		return []Hit{}, nil
	}
	if err := s.catchUp(ctx, userID); err != nil {
		return nil, err
	}
	query := `SELECT ` + noteColumns + `, snippet(notes_fts, -1, '` + markOpen + `', '` + markClose + `', '…', 14)
		FROM notes_fts JOIN notes n ON n.rowid = notes_fts.rowid
		WHERE notes_fts MATCH ? AND n.user_id = ?`
	args := []any{match, userID}
	if opt.Notebook != "" {
		query += ` AND (n.notebook = ? OR substr(n.notebook, 1, ?) = ?)`
		args = append(args, opt.Notebook, len(opt.Notebook)+1, opt.Notebook+"/")
	}
	if opt.Tag != "" {
		query += ` AND EXISTS (SELECT 1 FROM note_tags t WHERE t.node_id = n.node_id AND t.tag = ?)`
		args = append(args, opt.Tag)
	}
	query += fmt.Sprintf(` ORDER BY bm25(notes_fts, 10.0, 5.0, 1.0) LIMIT %d`, maxHits)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Hit{}
	for rows.Next() {
		var snip string
		n, err := scanNote(rows, &snip)
		if err != nil {
			return nil, err
		}
		out = append(out, Hit{Note: n, Match: segments(snip)})
	}
	return out, rows.Err()
}

// segments splits a marked snippet into plain and matching parts.
func segments(s string) []Segment {
	var out []Segment
	hit := false
	for s != "" {
		mark := markOpen
		if hit {
			mark = markClose
		}
		before, after, found := strings.Cut(s, mark)
		if before != "" {
			out = append(out, Segment{Text: before, Hit: hit})
		}
		if !found {
			break
		}
		s, hit = after, !hit
	}
	return out
}

type Notebook struct {
	Path  string
	Count int // notes directly in it
}

type Tag struct {
	Name  string
	Count int
}

// Overview lists notebooks (folders, empty ones too) and tags.
type Overview struct {
	FolderID  string // the Notes folder; '' until it exists
	Total     int
	Notebooks []Notebook
	Tags      []Tag
}

func (s *Service) Overview(ctx context.Context, userID string) (Overview, error) {
	if err := s.catchUp(ctx, userID); err != nil {
		return Overview{}, err
	}
	ov := Overview{Notebooks: []Notebook{}, Tags: []Tag{}}
	if root, err := s.files.Resolve(ctx, userID, Folder); err == nil && root.IsDir() {
		ov.FolderID = root.ID
	} else if err != nil && !errors.Is(err, files.ErrNotFound) {
		return Overview{}, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM notes WHERE user_id = ?`, userID).Scan(&ov.Total); err != nil {
		return Overview{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.path, (SELECT count(*) FROM notes n WHERE n.user_id = f.user_id AND n.notebook = f.path)
		FROM note_folders f WHERE f.user_id = ? ORDER BY f.path`, userID)
	if err != nil {
		return Overview{}, err
	}
	for rows.Next() {
		var nb Notebook
		if err := rows.Scan(&nb.Path, &nb.Count); err != nil {
			rows.Close()
			return Overview{}, err
		}
		ov.Notebooks = append(ov.Notebooks, nb)
	}
	rows.Close()
	rows, err = s.db.QueryContext(ctx, `
		SELECT min(tag), count(*) FROM note_tags WHERE user_id = ?
		GROUP BY tag COLLATE NOCASE ORDER BY count(*) DESC, min(tag) LIMIT 200`, userID)
	if err != nil {
		return Overview{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.Name, &t.Count); err != nil {
			return Overview{}, err
		}
		ov.Tags = append(ov.Tags, t)
	}
	return ov, rows.Err()
}

// note returns the node for a note id, checking it is a note.
func (s *Service) note(ctx context.Context, userID, id string) (files.Node, string, error) {
	n, err := s.files.Get(ctx, userID, id)
	if err != nil {
		return files.Node{}, "", err
	}
	rel, ok := relPath(n.Path)
	if !ok || n.IsDir() || !IsNoteName(n.Name) {
		return files.Node{}, "", ErrNotANote
	}
	return n, rel, nil
}

func noteFrom(n files.Node, rel string, p parsed) Note {
	return Note{
		ID: n.ID, Path: rel, Notebook: notebookOf(rel), Title: p.Title, Tags: p.Tags, Snippet: p.Snippet,
		Size: n.Size, MtimeMs: n.MtimeMs, Version: n.Version,
	}
}

func tooLarge() error {
	return ErrNoteTooLarge.With(map[string]any{"max_bytes": MaxNoteBytes})
}

// Get returns a note and its Markdown.
func (s *Service) Get(ctx context.Context, userID, id string) (Note, []byte, error) {
	n, rel, err := s.note(ctx, userID, id)
	if err != nil {
		return Note{}, nil, err
	}
	if n.Size > MaxNoteBytes {
		return Note{}, nil, tooLarge()
	}
	content, err := s.read(ctx, userID, id, MaxNoteBytes+1)
	if err != nil {
		return Note{}, nil, err
	}
	if len(content) > MaxNoteBytes {
		return Note{}, nil, tooLarge()
	}
	return noteFrom(n, rel, parse(n.Name, content)), content, nil
}

// Save replaces a note's Markdown if it is still at version (else
// version_conflict, with the current version).
func (s *Service) Save(ctx context.Context, userID, id string, version int64, content []byte) (Note, error) {
	if len(content) > MaxNoteBytes {
		return Note{}, tooLarge()
	}
	n, rel, err := s.note(ctx, userID, id)
	if err != nil {
		return Note{}, err
	}
	saved, err := s.write(ctx, userID, n.ParentID.String, n.Name, version, content)
	if err != nil {
		return Note{}, err
	}
	return noteFrom(*saved, rel, parse(saved.Name, content)), nil
}

func (s *Service) write(ctx context.Context, userID, parentID, name string, version int64, content []byte) (*files.Node, error) {
	w, err := s.files.NewWriter(ctx, userID, parentID, name, version, 0)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(content); err != nil {
		w.Abort()
		return nil, err
	}
	return w.Commit()
}

const maxTitleRunes = 200

// fileBase turns a title into a file name without extension: "/" and
// control characters become "-".
func fileBase(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > maxTitleRunes {
		return "", ErrInvalidTitle
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r < 0x20 || r == 0x7f {
			return '-'
		}
		return r
	}, title), nil
}

// Create makes a new note in a notebook (” for the top of /Notes), named
// after its title; " 2", " 3"… are added if the name is taken.
func (s *Service) Create(ctx context.Context, userID, notebook, title string, content []byte) (Note, error) {
	if len(content) > MaxNoteBytes {
		return Note{}, tooLarge()
	}
	base, err := fileBase(title)
	if err != nil {
		return Note{}, err
	}
	folder, err := s.EnsureNotebook(ctx, userID, notebook)
	if err != nil {
		return Note{}, err
	}
	for i := 1; i <= 100; i++ {
		name := base + ".md"
		if i > 1 {
			name = fmt.Sprintf("%s %d.md", base, i)
		}
		n, err := s.write(ctx, userID, folder.ID, name, 0, content)
		if errors.Is(err, files.ErrNameTaken) || errors.Is(err, files.ErrVersionConflict) {
			continue
		}
		if errors.Is(err, files.ErrInvalidName) {
			return Note{}, ErrInvalidTitle
		}
		if err != nil {
			return Note{}, err
		}
		rel, _ := relPath(n.Path)
		return noteFrom(*n, rel, parse(n.Name, content)), nil
	}
	return Note{}, files.ErrNameTaken
}

// EnsureNotebook returns the folder for a notebook path, creating it (and
// /Notes) if needed.
func (s *Service) EnsureNotebook(ctx context.Context, userID, notebook string) (files.Node, error) {
	parts, err := files.SplitPath("/" + strings.Trim(notebook, "/"))
	if err != nil {
		return files.Node{}, ErrInvalidNotebook
	}
	for _, p := range parts {
		if strings.HasPrefix(p, ".") {
			return files.Node{}, ErrInvalidNotebook
		}
	}
	dir, err := s.files.Root(ctx, userID)
	if err != nil {
		return files.Node{}, err
	}
	for _, name := range append([]string{strings.TrimPrefix(Folder, "/")}, parts...) {
		next, err := s.files.Resolve(ctx, userID, files.JoinPath(dir.Path, name))
		if errors.Is(err, files.ErrNotFound) {
			next, err = s.files.Mkdir(ctx, userID, dir.ID, name)
			if errors.Is(err, files.ErrNameTaken) { // made meanwhile, or a file has the name
				next, err = s.files.Resolve(ctx, userID, files.JoinPath(dir.Path, name))
			}
			if errors.Is(err, files.ErrInvalidName) {
				return files.Node{}, ErrInvalidNotebook
			}
		}
		if err != nil {
			return files.Node{}, err
		}
		if !next.IsDir() {
			return files.Node{}, ErrInvalidNotebook
		}
		dir = next
	}
	return dir, nil
}

// imageTypes are the attachments the preview shows. SVG is left out: it can
// carry scripts.
var imageTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/avif": true,
}

// Attachment opens an image a note links to with a relative path ("a.png",
// "attachments/a.png", "../a.png"), or one from the top of /Notes ("/a.png").
// It must be inside /Notes.
func (s *Service) Attachment(ctx context.Context, userID, noteID, link string) (io.ReadSeekCloser, files.Node, error) {
	n, _, err := s.note(ctx, userID, noteID)
	if err != nil {
		return nil, files.Node{}, err
	}
	var target string
	if strings.HasPrefix(link, "/") {
		target = path.Join(Folder, link)
	} else {
		target = path.Join(path.Dir(n.Path), link)
	}
	if _, ok := relPath(target); !ok {
		return nil, files.Node{}, files.ErrNotFound
	}
	a, err := s.files.Resolve(ctx, userID, target)
	if err != nil {
		return nil, files.Node{}, err
	}
	if a.IsDir() || !imageTypes[a.Mime] {
		return nil, files.Node{}, files.ErrNotFound
	}
	f, node, err := s.files.Open(ctx, userID, a.ID)
	if err != nil {
		return nil, files.Node{}, err
	}
	return f, node, nil
}
