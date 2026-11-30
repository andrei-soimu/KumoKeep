package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// UploadRequest describes a file to create or replace.
type UploadRequest struct {
	ParentID string
	Name     string
	Length   int64
	// BaseVersion is the version of the existing file being replaced, or 0
	// to create a new file. A mismatch is a version_conflict: the server
	// never overwrites a file the client hasn't seen.
	BaseVersion int64
	SHA256      []byte // optional; verified when the upload completes
	MtimeMs     int64  // optional; defaults to now
}

// checkTarget validates the destination of an upload against the current state.
// It returns the existing file (if replacing) and the quota delta.
func (s *Service) checkTarget(ctx context.Context, q *store.Queries, dbtx store.DBTX, userID, parentID, name string, baseVersion, length int64) (*Node, int64, error) {
	parent, err := s.getLive(ctx, q, dbtx, userID, parentID)
	if err != nil {
		return nil, 0, err
	}
	if !parent.IsDir() {
		return nil, 0, ErrNotADirectory
	}
	c, err := q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: userID, ParentID: nullStr(parent.ID), Name: name})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if baseVersion > 0 {
			return nil, 0, conflict(0) // it was deleted or renamed since the client saw it
		}
		return &Node{Node: store.Node{ParentID: nullStr(parent.ID)}, Path: JoinPath(parent.Path, name)}, length, nil
	case err != nil:
		return nil, 0, err
	case c.Kind == KindDir:
		return nil, 0, ErrNameTaken
	case baseVersion != AnyVersion && c.Version != baseVersion:
		return nil, 0, conflict(c.Version)
	}
	return &Node{Node: c, Path: JoinPath(parent.Path, name)}, length - c.Size, nil
}

// CreateUpload starts an upload. A zero-length upload completes immediately
// and returns the resulting node.
func (s *Service) CreateUpload(ctx context.Context, userID string, req UploadRequest) (store.Upload, *Node, error) {
	name, err := NormalizeName(req.Name)
	if err != nil {
		return store.Upload{}, nil, err
	}
	if req.Length < 0 {
		return store.Upload{}, nil, invalidUpload("length")
	}
	if req.Length > s.MaxUploadBytes {
		return store.Upload{}, nil, ErrUploadTooLarge.With(map[string]any{"max_bytes": s.MaxUploadBytes})
	}
	if req.SHA256 != nil && len(req.SHA256) != sha256.Size {
		return store.Upload{}, nil, invalidUpload("sha256")
	}
	if _, err := s.root(ctx, s.q, userID); err != nil {
		return store.Upload{}, nil, err
	}
	// Fail fast on conflicts and quota; both are checked again on completion.
	_, delta, err := s.checkTarget(ctx, s.q, s.db, userID, req.ParentID, name, req.BaseVersion, req.Length)
	if err != nil {
		return store.Upload{}, nil, err
	}
	if err := s.checkQuota(ctx, s.q, userID, delta); err != nil {
		return store.Upload{}, nil, err
	}

	root, err := s.openRoot(userID)
	if err != nil {
		return store.Upload{}, nil, err
	}
	defer root.Close()
	now := s.now()
	mtime := req.MtimeMs
	if mtime <= 0 {
		mtime = now.UnixMilli()
	}
	up := store.Upload{
		ID: uuid.NewString(), UserID: userID, ParentID: req.ParentID, Name: name, Length: req.Length,
		BaseVersion: req.BaseVersion, Sha256: req.SHA256, MtimeMs: mtime,
		CreatedAt: now.Unix(), ExpiresAt: now.Add(UploadTTL).Unix(),
	}
	f, err := root.OpenFile(uploadPath(up.ID), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return store.Upload{}, nil, err
	}
	f.Close()
	if err := s.q.CreateUpload(ctx, store.CreateUploadParams{
		ID: up.ID, UserID: userID, ParentID: up.ParentID, Name: name, Length: up.Length,
		BaseVersion: up.BaseVersion, Sha256: up.Sha256, MtimeMs: mtime, CreatedAt: up.CreatedAt, ExpiresAt: up.ExpiresAt,
	}); err != nil {
		_ = root.Remove(uploadPath(up.ID))
		return store.Upload{}, nil, err
	}
	if up.Length == 0 {
		n, err := s.finalize(ctx, root, up)
		return up, n, err
	}
	return up, nil, nil
}

// GetUpload returns an unexpired upload of the user.
func (s *Service) GetUpload(ctx context.Context, userID, id string) (store.Upload, error) {
	up, err := s.q.GetUpload(ctx, store.GetUploadParams{ID: id, UserID: userID, ExpiresAt: s.now().Unix()})
	if errors.Is(err, sql.ErrNoRows) {
		return store.Upload{}, ErrNotFound
	}
	return up, err
}

// WriteUpload appends body at offset. Bytes received before a dropped
// connection are kept, so the client can resume from the new offset. When
// the last byte arrives the upload is finalized and the node returned.
func (s *Service) WriteUpload(ctx context.Context, userID, id string, offset int64, body io.Reader) (store.Upload, *Node, error) {
	m, _ := s.uploadLocks.LoadOrStore(id, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	if !mu.TryLock() {
		return store.Upload{}, nil, ErrUploadBusy
	}
	defer mu.Unlock()

	up, err := s.GetUpload(ctx, userID, id)
	if err != nil {
		return store.Upload{}, nil, err
	}
	if offset != up.Received {
		return up, nil, ErrUploadOffset.With(map[string]any{"offset": up.Received})
	}
	root, err := s.openRoot(userID)
	if err != nil {
		return up, nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(uploadPath(id), os.O_WRONLY, 0)
	if err != nil {
		return up, nil, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return up, nil, err
	}
	n, copyErr := io.Copy(f, io.LimitReader(body, up.Length-up.Received))
	if err := f.Close(); err != nil && copyErr == nil {
		copyErr = err
	}
	up.Received += n
	if err := s.q.SetUploadReceived(ctx, store.SetUploadReceivedParams{Received: up.Received, ID: id, UserID: userID}); err != nil {
		return up, nil, err
	}
	if copyErr != nil {
		return up, nil, copyErr
	}
	if up.Received < up.Length {
		return up, nil, nil
	}
	// The client must not send more than Upload-Length.
	if extra, _ := body.Read(make([]byte, 1)); extra > 0 {
		_ = s.terminate(ctx, root, userID, id)
		return up, nil, ErrUploadTooLarge.With(map[string]any{"max_bytes": up.Length})
	}
	node, err := s.finalize(ctx, root, up)
	return up, node, err
}

// finalize verifies a complete upload and moves it into place. On any
// failure the upload is discarded and the client starts over.
func (s *Service) finalize(ctx context.Context, root *os.Root, up store.Upload) (_ *Node, err error) {
	defer func() {
		if err != nil {
			_ = s.terminate(ctx, root, up.UserID, up.ID)
		}
	}()
	sum, head, err := hashFile(root, uploadPath(up.ID), true)
	if err != nil {
		return nil, err
	}
	if up.Sha256 != nil && !bytes.Equal(sum, up.Sha256) {
		return nil, ErrChecksum
	}
	n, err := s.commit(ctx, root, pendingFile{
		tmp: uploadPath(up.ID), uploadID: up.ID, userID: up.UserID, parentID: up.ParentID, name: up.Name,
		baseVersion: up.BaseVersion, length: up.Length, sum: sum, head: head, mtimeMs: up.MtimeMs,
	})
	if err != nil {
		return nil, err
	}
	s.uploadLocks.Delete(up.ID)
	return n, nil
}

// AnyVersion as a base version replaces whatever file is at the name
// (WebDAV PUT semantics) instead of requiring the version the client saw.
const AnyVersion = -1

// pendingFile is complete, verified content in the user's .uploads folder,
// waiting to be published at parentID/name.
type pendingFile struct {
	tmp         string // path inside the user root
	uploadID    string // tus upload to delete on success, if any
	userID      string
	parentID    string
	name        string
	baseVersion int64 // version being replaced, 0 = must not exist, AnyVersion = replace any
	length      int64
	sum, head   []byte
	mtimeMs     int64
}

func detectMime(name string, head []byte) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return http.DetectContentType(head)
}

// commit publishes a pending file: re-checks the target version and quota
// under the user lock, records the change and atomically renames the content
// into place.
func (s *Service) commit(ctx context.Context, root *os.Root, p pendingFile) (*Node, error) {
	mimeType := detectMime(p.name, p.head)
	mtime := time.UnixMilli(p.mtimeMs)
	if err := root.Chtimes(p.tmp, mtime, mtime); err != nil {
		return nil, err
	}

	unlock := s.lockUser(p.userID)
	defer unlock()
	var out Node
	var seq int64
	err := s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		target, delta, err := s.checkTarget(ctx, q, dbtx, p.userID, p.parentID, p.name, p.baseVersion, p.length)
		if err != nil {
			return err
		}
		if err := s.checkQuota(ctx, q, p.userID, delta); err != nil {
			return err
		}
		if target.ID == "" { // a new name: don't clobber a file placed there outside KumoKeep
			if _, err := root.Lstat(diskPath(target.Path)); err == nil {
				return ErrNameTaken
			}
		}
		now := s.now().Unix()
		var n store.Node
		op := "update"
		if target.ID == "" {
			op = "create"
			n, err = q.InsertNode(ctx, store.InsertNodeParams{
				ID: uuid.NewString(), UserID: p.userID, ParentID: target.ParentID, Name: p.name, Kind: KindFile,
				Size: p.length, Sha256: p.sum, Mime: mimeType, MtimeMs: p.mtimeMs, Version: 1, CreatedAt: now, UpdatedAt: now,
			})
		} else {
			n, err = q.UpdateNodeContent(ctx, store.UpdateNodeContentParams{
				Size: p.length, Sha256: p.sum, Mime: mimeType, MtimeMs: p.mtimeMs, UpdatedAt: now, ID: target.ID, UserID: p.userID,
			})
		}
		if err != nil {
			return err
		}
		if seq, err = s.record(ctx, q, p.userID, n.ID, op); err != nil {
			return err
		}
		if p.uploadID != "" {
			if err := q.DeleteUpload(ctx, store.DeleteUploadParams{ID: p.uploadID, UserID: p.userID}); err != nil {
				return err
			}
		}
		// Atomic replace. Last step before commit: if the commit then fails,
		// the content is newer than the index, which a rescan reconciles.
		if err := root.Rename(p.tmp, diskPath(target.Path)); err != nil {
			return err
		}
		out = Node{Node: n, Path: target.Path}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Events.Publish(p.userID, seq)
	return &out, nil
}

// hashFile returns the SHA-256 of a file and its first 512 bytes (for MIME
// sniffing). With sync it also fsyncs the file, so content about to be
// published is durable first.
func hashFile(root *os.Root, name string, sync bool) ([]byte, []byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	h := sha256.New()
	head := make([]byte, 512)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, nil, err
	}
	head = head[:n]
	h.Write(head)
	if _, err := io.Copy(h, f); err != nil {
		return nil, nil, err
	}
	if sync {
		if err := f.Sync(); err != nil {
			return nil, nil, err
		}
	}
	return h.Sum(nil), head, nil
}

// TerminateUpload cancels an upload and deletes its data.
func (s *Service) TerminateUpload(ctx context.Context, userID, id string) error {
	if _, err := s.GetUpload(ctx, userID, id); err != nil {
		return err
	}
	root, err := s.openRoot(userID)
	if err != nil {
		return err
	}
	defer root.Close()
	return s.terminate(ctx, root, userID, id)
}

func (s *Service) terminate(ctx context.Context, root *os.Root, userID, id string) error {
	s.uploadLocks.Delete(id)
	if err := root.Remove(uploadPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.q.DeleteUpload(ctx, store.DeleteUploadParams{ID: id, UserID: userID})
}

// CleanupExpiredUploads removes uploads that weren't finished within UploadTTL.
func (s *Service) CleanupExpiredUploads(ctx context.Context) (int, error) {
	ups, err := s.q.ListExpiredUploads(ctx, s.now().Unix())
	if err != nil {
		return 0, err
	}
	for _, up := range ups {
		root, err := s.openRoot(up.UserID)
		if err != nil {
			return 0, err
		}
		err = s.terminate(ctx, root, up.UserID, up.ID)
		root.Close()
		if err != nil {
			return 0, err
		}
	}
	return len(ups), nil
}
