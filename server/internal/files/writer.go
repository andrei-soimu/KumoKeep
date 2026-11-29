package files

import (
	"context"
	"crypto/sha256"
	"errors"
	"hash"
	"os"
	"path"

	"github.com/google/uuid"
)

// FileWriter streams new content for parentID/name into the user's .uploads
// folder and publishes it on Commit, through the same checks as tus uploads
// (quota, hash, atomic rename, journal). Used where the length isn't known up
// front, such as WebDAV PUT. Nothing is visible until Commit succeeds.
type FileWriter struct {
	s           *Service
	ctx         context.Context
	root        *os.Root
	f           *os.File
	tmp         string
	userID      string
	parentID    string
	name        string
	baseVersion int64
	mtimeMs     int64
	h           hash.Hash
	head        []byte
	n           int64
	done        bool
	node        *Node
}

// NewWriter starts writing a file. baseVersion is as for uploads; pass
// AnyVersion to replace whatever file has that name.
func (s *Service) NewWriter(ctx context.Context, userID, parentID, name string, baseVersion, mtimeMs int64) (*FileWriter, error) {
	name, err := NormalizeName(name)
	if err != nil {
		return nil, err
	}
	parent, err := s.Get(ctx, userID, parentID)
	if err != nil {
		return nil, err
	}
	if !parent.IsDir() {
		return nil, ErrNotADirectory
	}
	// Fail early on a name that is a folder, or a version conflict.
	if _, _, err := s.checkTarget(ctx, s.q, s.db, userID, parentID, name, baseVersion, 0); err != nil {
		return nil, err
	}
	root, err := s.openRoot(userID)
	if err != nil {
		return nil, err
	}
	tmp := uploadPath(uuid.NewString())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		root.Close()
		return nil, err
	}
	if mtimeMs <= 0 {
		mtimeMs = s.now().UnixMilli()
	}
	return &FileWriter{
		s: s, ctx: ctx, root: root, f: f, tmp: tmp, userID: userID, parentID: parentID, name: name,
		baseVersion: baseVersion, mtimeMs: mtimeMs, h: sha256.New(), head: make([]byte, 0, 512),
	}, nil
}

func (w *FileWriter) Write(p []byte) (int, error) {
	if w.done {
		return 0, os.ErrClosed
	}
	if w.n+int64(len(p)) > w.s.MaxUploadBytes {
		return 0, ErrUploadTooLarge.With(map[string]any{"max_bytes": w.s.MaxUploadBytes})
	}
	n, err := w.f.Write(p)
	w.h.Write(p[:n])
	if room := cap(w.head) - len(w.head); room > 0 {
		w.head = append(w.head, p[:min(n, room)]...)
	}
	w.n += int64(n)
	return n, err
}

// Written is the number of bytes written so far.
func (w *FileWriter) Written() int64 { return w.n }

// Name is the normalised file name being written.
func (w *FileWriter) Name() string { return w.name }

// Node is the published file after a successful Commit.
func (w *FileWriter) Node() *Node { return w.node }

// Commit publishes the content. On failure nothing changes and the data is discarded.
func (w *FileWriter) Commit() (*Node, error) {
	if w.done {
		return w.node, errors.New("files: writer already finished")
	}
	w.done = true
	defer w.root.Close()
	syncErr := w.f.Sync()
	closeErr := w.f.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		_ = w.root.Remove(w.tmp)
		return nil, err
	}
	n, err := w.s.commit(w.ctx, w.root, pendingFile{
		tmp: w.tmp, userID: w.userID, parentID: w.parentID, name: w.name, baseVersion: w.baseVersion,
		length: w.n, sum: w.h.Sum(nil), head: w.head, mtimeMs: w.mtimeMs,
	})
	if err != nil {
		_ = w.root.Remove(w.tmp)
		return nil, err
	}
	w.node = n
	return n, nil
}

// Abort discards the content. Safe to call after Commit (it does nothing then).
func (w *FileWriter) Abort() {
	if w.done {
		return
	}
	w.done = true
	w.f.Close()
	_ = w.root.Remove(w.tmp)
	w.root.Close()
}

// ParentAndName splits "/a/b/c.txt" into "/a/b" and "c.txt".
func ParentAndName(p string) (string, string) {
	dir, name := path.Split(path.Clean("/" + p))
	if dir != "/" {
		dir = path.Clean(dir)
	}
	return dir, name
}
