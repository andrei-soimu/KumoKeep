// Package files stores users' files on disk and indexes them in SQLite.
//
// Layout per user (see docs/ARCHITECTURE.md#data-storage):
//
//	users/<user-id>/files/...    the files, at their real paths
//	users/<user-id>/.trash/<id>  trashed files and folders
//	users/<user-id>/.uploads/<id> uploads in progress
//
// All disk access goes through an os.Root opened on users/<user-id>, so no
// path can escape it. Every change updates the nodes table and appends to
// the change journal in the same transaction.
package files

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/db"
	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

const (
	// TrashRetention is how long trashed items are kept before being purged.
	TrashRetention = 30 * 24 * time.Hour
	// UploadTTL is how long an unfinished upload can be resumed.
	UploadTTL = 24 * time.Hour
	// DefaultMaxUploadBytes caps a single upload unless configured otherwise.
	DefaultMaxUploadBytes = 64 << 30

	KindFile = "file"
	KindDir  = "dir"
)

// Node is a file or folder together with its path from the user's root.
type Node struct {
	store.Node
	Path string
}

func (n Node) IsDir() bool { return n.Kind == KindDir }

type Service struct {
	db      *sql.DB
	q       *store.Queries
	dataDir string
	log     *slog.Logger
	now     func() time.Time

	MaxUploadBytes int64
	Events         *Broker

	userLocks   sync.Map // user id → *sync.Mutex: serialises changes per user
	uploadLocks sync.Map // upload id → *sync.Mutex
	shareAccess shareAccessTokens
}

func NewService(database *sql.DB, dataDir string, log *slog.Logger) *Service {
	return &Service{
		db: database, q: store.New(database), dataDir: dataDir, log: log, now: time.Now,
		MaxUploadBytes: DefaultMaxUploadBytes,
		Events:         NewBroker(),
	}
}

func (s *Service) lockUser(userID string) func() {
	m, _ := s.userLocks.LoadOrStore(userID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// openRoot opens users/<id>, creating the layout on first use.
func (s *Service) openRoot(userID string) (*os.Root, error) {
	if _, err := uuid.Parse(userID); err != nil {
		return nil, fmt.Errorf("invalid user id %q", userID)
	}
	dir := filepath.Join(s.dataDir, "users", userID)
	for _, sub := range []string{"files", ".trash", ".uploads"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	return os.OpenRoot(dir)
}

// tx runs fn in a transaction, passing queries and the raw handle (for the
// recursive queries in paths.go), both bound to the transaction.
func (s *Service) tx(ctx context.Context, fn func(q *store.Queries, dbtx store.DBTX) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(s.q.WithTx(tx), tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) record(ctx context.Context, q *store.Queries, userID, nodeID, op string) (int64, error) {
	return q.InsertChange(ctx, store.InsertChangeParams{UserID: userID, NodeID: nodeID, Op: op, CreatedAt: s.now().Unix()})
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// root returns the user's root folder, creating it on first use.
func (s *Service) root(ctx context.Context, q *store.Queries, userID string) (Node, error) {
	n, err := q.GetRoot(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		now := s.now()
		n, err = q.InsertNode(ctx, store.InsertNodeParams{
			ID: uuid.NewString(), UserID: userID, Name: "", Kind: KindDir, Mime: "",
			MtimeMs: now.UnixMilli(), Version: 1, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
		if db.IsUniqueViolation(err) { // created concurrently
			n, err = q.GetRoot(ctx, userID)
		}
	}
	return Node{Node: n, Path: "/"}, err
}

// Root returns the user's root folder.
func (s *Service) Root(ctx context.Context, userID string) (Node, error) {
	return s.root(ctx, s.q, userID)
}

// getLive loads a node that is not in the trash (nor under a trashed folder).
func (s *Service) getLive(ctx context.Context, q *store.Queries, dbtx store.DBTX, userID, id string) (Node, error) {
	n, err := q.GetNode(ctx, store.GetNodeParams{ID: id, UserID: userID})
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	if err != nil {
		return Node{}, err
	}
	p, live, err := nodePath(ctx, dbtx, userID, id)
	if err != nil {
		return Node{}, err
	}
	if !live {
		return Node{}, ErrNotFound
	}
	return Node{Node: n, Path: p}, nil
}

// Get returns a live node by id.
func (s *Service) Get(ctx context.Context, userID, id string) (Node, error) {
	if _, err := s.root(ctx, s.q, userID); err != nil {
		return Node{}, err
	}
	return s.getLive(ctx, s.q, s.db, userID, id)
}

// Resolve returns the live node at a path like "/Photos/2026".
func (s *Service) Resolve(ctx context.Context, userID, p string) (Node, error) {
	parts, err := SplitPath(p)
	if err != nil {
		return Node{}, err
	}
	n, err := s.root(ctx, s.q, userID)
	if err != nil {
		return Node{}, err
	}
	for _, name := range parts {
		c, err := s.q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: userID, ParentID: nullStr(n.ID), Name: name})
		if errors.Is(err, sql.ErrNoRows) {
			return Node{}, ErrNotFound
		}
		if err != nil {
			return Node{}, err
		}
		n = Node{Node: c, Path: JoinPath(n.Path, name)}
	}
	return n, nil
}

// Children lists a folder's live children, folders first.
func (s *Service) Children(ctx context.Context, userID, id string) ([]Node, error) {
	parent, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if !parent.IsDir() {
		return nil, ErrNotADirectory
	}
	rows, err := s.q.ListLiveChildren(ctx, store.ListLiveChildrenParams{UserID: userID, ParentID: nullStr(parent.ID)})
	if err != nil {
		return nil, err
	}
	out := make([]Node, len(rows))
	for i, c := range rows {
		out[i] = Node{Node: c, Path: JoinPath(parent.Path, c.Name)}
	}
	return out, nil
}

// nameFree reports whether name is unused in parent, both in the index and on
// disk (a file placed there outside KumoKeep must not be overwritten).
func nameFree(ctx context.Context, q *store.Queries, root *os.Root, userID string, parent Node, name, exceptID string) (bool, error) {
	c, err := q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: userID, ParentID: nullStr(parent.ID), Name: name})
	if err == nil && c.ID != exceptID {
		return false, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil { // the name belongs to exceptID itself
		return true, nil
	}
	if _, err := root.Lstat(diskPath(JoinPath(parent.Path, name))); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, nil
}

// Mkdir creates a folder.
func (s *Service) Mkdir(ctx context.Context, userID, parentID, name string) (Node, error) {
	name, err := NormalizeName(name)
	if err != nil {
		return Node{}, err
	}
	unlock := s.lockUser(userID)
	defer unlock()
	root, err := s.openRoot(userID)
	if err != nil {
		return Node{}, err
	}
	defer root.Close()

	var out Node
	var seq int64
	var created string
	err = s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		if _, err := s.root(ctx, q, userID); err != nil {
			return err
		}
		parent, err := s.getLive(ctx, q, dbtx, userID, parentID)
		if err != nil {
			return err
		}
		if !parent.IsDir() {
			return ErrNotADirectory
		}
		if free, err := nameFree(ctx, q, root, userID, parent, name, ""); err != nil {
			return err
		} else if !free {
			return ErrNameTaken
		}
		p := JoinPath(parent.Path, name)
		if err := root.Mkdir(diskPath(p), 0o700); err != nil {
			return err
		}
		created = diskPath(p)
		now := s.now()
		n, err := q.InsertNode(ctx, store.InsertNodeParams{
			ID: uuid.NewString(), UserID: userID, ParentID: nullStr(parent.ID), Name: name, Kind: KindDir,
			MtimeMs: now.UnixMilli(), Version: 1, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
		if err != nil {
			return err
		}
		out = Node{Node: n, Path: p}
		seq, err = s.record(ctx, q, userID, n.ID, "create")
		return err
	})
	if err != nil {
		if created != "" {
			_ = root.Remove(created)
		}
		return Node{}, err
	}
	s.Events.Publish(userID, seq)
	return out, nil
}

// Move renames and/or moves a node. newParentID or newName may be empty to
// keep the current one. ifVersion > 0 makes the move conditional.
func (s *Service) Move(ctx context.Context, userID, id, newParentID, newName string, ifVersion int64) (Node, error) {
	if newName != "" {
		var err error
		if newName, err = NormalizeName(newName); err != nil {
			return Node{}, err
		}
	}
	unlock := s.lockUser(userID)
	defer unlock()
	root, err := s.openRoot(userID)
	if err != nil {
		return Node{}, err
	}
	defer root.Close()

	var out Node
	var seq int64
	var renamed [2]string
	err = s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		n, err := s.getLive(ctx, q, dbtx, userID, id)
		if err != nil {
			return err
		}
		if !n.ParentID.Valid {
			return ErrRootReadonly
		}
		if ifVersion > 0 && n.Version != ifVersion {
			return conflict(n.Version)
		}
		if newParentID == "" {
			newParentID = n.ParentID.String
		}
		if newName == "" {
			newName = n.Name
		}
		parent, err := s.getLive(ctx, q, dbtx, userID, newParentID)
		if err != nil {
			return err
		}
		if !parent.IsDir() {
			return ErrNotADirectory
		}
		if n.IsDir() && (parent.ID == n.ID || len(parent.Path) > len(n.Path) && parent.Path[:len(n.Path)+1] == n.Path+"/") {
			return ErrInvalidMove
		}
		if parent.ID == n.ParentID.String && newName == n.Name {
			out = n // nothing to do
			return nil
		}
		if free, err := nameFree(ctx, q, root, userID, parent, newName, n.ID); err != nil {
			return err
		} else if !free {
			return ErrNameTaken
		}
		from, to := diskPath(n.Path), diskPath(JoinPath(parent.Path, newName))
		if err := root.Rename(from, to); err != nil {
			return err
		}
		renamed = [2]string{from, to}
		m, err := q.MoveNode(ctx, store.MoveNodeParams{
			ParentID: nullStr(parent.ID), Name: newName, UpdatedAt: s.now().Unix(), ID: n.ID, UserID: userID,
		})
		if err != nil {
			return err
		}
		out = Node{Node: m, Path: JoinPath(parent.Path, newName)}
		seq, err = s.record(ctx, q, userID, n.ID, "move")
		return err
	})
	if err != nil {
		if renamed[0] != "" {
			_ = root.Rename(renamed[1], renamed[0])
		}
		return Node{}, err
	}
	if seq > 0 {
		s.Events.Publish(userID, seq)
	}
	return out, nil
}

// Trash moves a node (and, for a folder, everything in it) to the trash.
func (s *Service) Trash(ctx context.Context, userID, id string, ifVersion int64) error {
	unlock := s.lockUser(userID)
	defer unlock()
	root, err := s.openRoot(userID)
	if err != nil {
		return err
	}
	defer root.Close()

	var seq int64
	var renamed [2]string
	err = s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		n, err := s.getLive(ctx, q, dbtx, userID, id)
		if err != nil {
			return err
		}
		if !n.ParentID.Valid {
			return ErrRootReadonly
		}
		if ifVersion > 0 && n.Version != ifVersion {
			return conflict(n.Version)
		}
		from, to := diskPath(n.Path), trashPath(n.ID)
		if err := root.Rename(from, to); err != nil {
			return err
		}
		renamed = [2]string{from, to}
		now := s.now().Unix()
		if _, err := q.TrashNode(ctx, store.TrashNodeParams{
			TrashedAt: sql.NullInt64{Int64: now, Valid: true}, UpdatedAt: now, ID: n.ID, UserID: userID,
		}); err != nil {
			return err
		}
		seq, err = s.record(ctx, q, userID, n.ID, "delete")
		return err
	})
	if err != nil {
		if renamed[0] != "" {
			_ = root.Rename(renamed[1], renamed[0])
		}
		return err
	}
	s.Events.Publish(userID, seq)
	return nil
}

// TrashItem is a trashed node with the path it had before being trashed.
type TrashItem struct {
	Node
	OriginalPath string
}

// ListTrash returns the user's trashed items, newest first. Items inside a
// trashed folder are not listed separately.
func (s *Service) ListTrash(ctx context.Context, userID string) ([]TrashItem, error) {
	rows, err := s.q.ListTrash(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]TrashItem, 0, len(rows))
	for _, n := range rows {
		orig := "/" + n.Name
		if p, _, err := nodePath(ctx, s.db, userID, n.ParentID.String); err == nil {
			orig = JoinPath(p, n.Name)
		}
		out = append(out, TrashItem{Node: Node{Node: n}, OriginalPath: orig})
	}
	return out, nil
}

// Restore moves a trashed node back to its folder, or to the root if that
// folder is gone. If the name is taken it gets a number: "report (2).pdf".
func (s *Service) Restore(ctx context.Context, userID, id string) (Node, error) {
	unlock := s.lockUser(userID)
	defer unlock()
	root, err := s.openRoot(userID)
	if err != nil {
		return Node{}, err
	}
	defer root.Close()

	var out Node
	var seq int64
	var renamed [2]string
	err = s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		n, err := q.GetNode(ctx, store.GetNodeParams{ID: id, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) || err == nil && !n.TrashedAt.Valid {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		parent, err := s.getLive(ctx, q, dbtx, userID, n.ParentID.String)
		if errors.Is(err, ErrNotFound) {
			parent, err = s.root(ctx, q, userID)
		}
		if err != nil {
			return err
		}
		name := n.Name
		for i := 2; ; i++ {
			free, err := nameFree(ctx, q, root, userID, parent, name, "")
			if err != nil {
				return err
			}
			if free {
				break
			}
			if i > 1000 {
				return ErrNameTaken
			}
			name = numberedName(n.Name, i)
		}
		from, to := trashPath(n.ID), diskPath(JoinPath(parent.Path, name))
		if err := root.Rename(from, to); err != nil {
			return err
		}
		renamed = [2]string{from, to}
		r, err := q.RestoreNode(ctx, store.RestoreNodeParams{
			ParentID: nullStr(parent.ID), Name: name, UpdatedAt: s.now().Unix(), ID: n.ID, UserID: userID,
		})
		if err != nil {
			return err
		}
		out = Node{Node: r, Path: JoinPath(parent.Path, name)}
		seq, err = s.record(ctx, q, userID, n.ID, "restore")
		return err
	})
	if err != nil {
		if renamed[0] != "" {
			_ = root.Rename(renamed[1], renamed[0])
		}
		return Node{}, err
	}
	s.Events.Publish(userID, seq)
	return out, nil
}

// Purge permanently deletes a trashed node and everything under it.
func (s *Service) Purge(ctx context.Context, userID, id string) error {
	unlock := s.lockUser(userID)
	defer unlock()
	var seq int64
	err := s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		n, err := q.GetNode(ctx, store.GetNodeParams{ID: id, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) || err == nil && !n.TrashedAt.Valid {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		root, err := s.root(ctx, q, userID)
		if err != nil {
			return err
		}
		if err := detachTrashed(ctx, dbtx, userID, id, root.ID); err != nil {
			return err
		}
		if err := q.DeleteNode(ctx, store.DeleteNodeParams{ID: id, UserID: userID}); err != nil {
			return err
		}
		seq, err = s.record(ctx, q, userID, id, "purge")
		return err
	})
	if err != nil {
		return err
	}
	// The index no longer references these bytes; remove them after commit.
	if root, err := s.openRoot(userID); err == nil {
		if err := root.RemoveAll(trashPath(id)); err != nil {
			s.log.Error("purge: removing trashed data failed", "user", userID, "node", id, "err", err)
		}
		root.Close()
	}
	s.Events.Publish(userID, seq)
	return nil
}

// EmptyTrash permanently deletes everything in the user's trash and says
// how many items (as ListTrash lists them) went.
func (s *Service) EmptyTrash(ctx context.Context, userID string) (int, error) {
	n := 0
	for {
		// Purging a folder leaves items trashed from it before it, now listed.
		items, err := s.ListTrash(ctx, userID)
		if err != nil || len(items) == 0 {
			return n, err
		}
		purged := 0
		for _, it := range items {
			if err := s.Purge(ctx, userID, it.ID); err != nil {
				if errors.Is(err, ErrNotFound) {
					continue // gone meanwhile
				}
				return n, err
			}
			purged++
		}
		if purged == 0 {
			return n, nil
		}
		n += purged
	}
}

// PurgeExpiredTrash permanently deletes items trashed longer than TrashRetention.
func (s *Service) PurgeExpiredTrash(ctx context.Context) (int, error) {
	rows, err := s.q.ListTrashedBefore(ctx, sql.NullInt64{Int64: s.now().Add(-TrashRetention).Unix(), Valid: true})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		if err := s.Purge(ctx, r.UserID, r.ID); err != nil && !errors.Is(err, ErrNotFound) {
			return n, err
		}
		n++
	}
	return n, nil
}

// Open opens a live file's content for reading. The caller closes it.
func (s *Service) Open(ctx context.Context, userID, id string) (*os.File, Node, error) {
	n, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, Node{}, err
	}
	if n.IsDir() {
		return nil, Node{}, ErrNotAFile
	}
	root, err := s.openRoot(userID)
	if err != nil {
		return nil, Node{}, err
	}
	defer root.Close() // files opened from a Root stay valid after it closes
	f, err := root.Open(diskPath(n.Path))
	if err != nil {
		return nil, Node{}, err
	}
	return f, n, nil
}

// Usage returns bytes used (including the trash) and the quota, if any.
func (s *Service) Usage(ctx context.Context, userID string) (used int64, quota sql.NullInt64, err error) {
	if used, err = s.q.UsageBytes(ctx, userID); err != nil {
		return 0, quota, err
	}
	quota, err = s.q.GetUserQuota(ctx, userID)
	return used, quota, err
}

func (s *Service) checkQuota(ctx context.Context, q *store.Queries, userID string, delta int64) error {
	if delta <= 0 {
		return nil
	}
	quota, err := q.GetUserQuota(ctx, userID)
	if err != nil || !quota.Valid {
		return err
	}
	used, err := q.UsageBytes(ctx, userID)
	if err != nil {
		return err
	}
	if used+delta > quota.Int64 {
		return ErrQuotaExceeded.With(map[string]any{"quota_bytes": quota.Int64, "used_bytes": used})
	}
	return nil
}
