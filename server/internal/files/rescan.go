package files

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// RescanSettle is how long a file must be left alone before a rescan picks it
// up, so a copy still in progress isn't indexed half-written.
const RescanSettle = 5 * time.Second

// RescanStats counts what a rescan changed in the index.
type RescanStats struct {
	Added, Updated, Removed int
	// Skipped entries can't be indexed: symlinks, devices, names KumoKeep
	// doesn't allow, or files still being written. They are left alone.
	Skipped int
}

func (a *RescanStats) add(b RescanStats) {
	a.Added += b.Added
	a.Updated += b.Updated
	a.Removed += b.Removed
	a.Skipped += b.Skipped
}

func (st RescanStats) Changed() bool { return st.Added+st.Updated+st.Removed > 0 }

// RescanAll rescans every user. See Rescan.
func (s *Service) RescanAll(ctx context.Context) (RescanStats, error) {
	ids, err := s.q.ListUserIDs(ctx)
	if err != nil {
		return RescanStats{}, err
	}
	var total RescanStats
	for _, id := range ids {
		st, err := s.Rescan(ctx, id)
		total.add(st)
		if err != nil {
			return total, err
		}
		if st.Changed() || st.Skipped > 0 {
			s.log.Info("rescan", "user", id, "added", st.Added, "updated", st.Updated, "removed", st.Removed, "skipped", st.Skipped)
		}
	}
	return total, nil
}

// Rescan brings the index in line with the user's files on disk, for changes
// made outside KumoKeep (files copied in by an admin, a restore from backup).
// Every difference goes through the journal like any other change:
//
//   - new files and folders are added (names are normalised to NFC on disk);
//   - files whose size or modification time changed are re-hashed, and
//     updated if the content differs;
//   - indexed items missing from disk are removed for good (purge), since
//     their data is gone;
//   - an item that changed kind (file ↔ folder) is removed and re-added.
//
// Hashing happens without holding the user's lock; each change is then
// applied under the lock only if neither disk nor index moved in between, so
// a rescan never undoes a concurrent upload, move or delete.
func (s *Service) Rescan(ctx context.Context, userID string) (RescanStats, error) {
	root, err := s.openRoot(userID)
	if err != nil {
		return RescanStats{}, err
	}
	defer root.Close()
	top, err := s.Root(ctx, userID)
	if err != nil {
		return RescanStats{}, err
	}
	r := &rescan{s: s, root: root, userID: userID}
	if err := r.trash(ctx); err != nil {
		return r.st, err
	}
	err = r.dir(ctx, top)
	return r.st, err
}

type rescan struct {
	s      *Service
	root   *os.Root
	userID string
	st     RescanStats
}

// dir reconciles one folder and recurses into its subfolders.
func (r *rescan) dir(ctx context.Context, dir Node) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := r.readDir(dir.Path)
	if err != nil {
		return err
	}
	rows, err := r.s.q.ListLiveChildren(ctx, store.ListLiveChildrenParams{UserID: r.userID, ParentID: nullStr(dir.ID)})
	if err != nil {
		return err
	}
	indexed := make(map[string]store.Node, len(rows))
	for _, c := range rows {
		indexed[c.Name] = c
	}

	onDisk := make(map[string]bool, len(entries))
	var subdirs []Node
	for _, e := range entries {
		name, ok, err := r.diskName(ctx, dir, e.Name())
		if err != nil {
			return err
		}
		if !ok {
			r.st.Skipped++
			continue
		}
		onDisk[name] = true
		p := JoinPath(dir.Path, name)
		fi, err := r.root.Lstat(diskPath(p))
		if errors.Is(err, fs.ErrNotExist) { // gone since the listing
			delete(onDisk, name)
			continue
		}
		if err != nil {
			return err
		}
		kind := KindFile
		switch {
		case fi.IsDir():
			kind = KindDir
		case !fi.Mode().IsRegular(): // symlink, socket, device, ...
			r.st.Skipped++
			delete(onDisk, name) // not indexable: an indexed node there is gone
			continue
		}

		n, known := indexed[name]
		if known && n.Kind != kind {
			if err := r.remove(ctx, Node{Node: n, Path: p}, true); err != nil {
				return err
			}
			known = false
		}
		switch {
		case kind == KindDir && known:
			subdirs = append(subdirs, Node{Node: n, Path: p})
		case kind == KindDir:
			added, err := r.addDir(ctx, dir, name, fi)
			if err != nil {
				return err
			}
			if added != nil {
				subdirs = append(subdirs, *added)
			}
		case known && fi.Size() == n.Size && fi.ModTime().UnixMilli() == n.MtimeMs:
			// unchanged
		default:
			var prev *store.Node
			if known {
				prev = &n
			}
			if err := r.file(ctx, dir, name, fi, prev); err != nil {
				return err
			}
		}
	}

	for name, n := range indexed {
		if !onDisk[name] {
			if err := r.remove(ctx, Node{Node: n, Path: JoinPath(dir.Path, name)}, false); err != nil {
				return err
			}
		}
	}
	for _, d := range subdirs {
		if err := r.dir(ctx, d); err != nil {
			return err
		}
	}
	return nil
}

func (r *rescan) readDir(p string) ([]fs.DirEntry, error) {
	f, err := r.root.Open(diskPath(p))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// diskName returns the indexable name of a directory entry. A valid name that
// isn't NFC (copied from macOS, say) is renamed to its NFC form on disk if
// that name is free; anything else is skipped.
func (r *rescan) diskName(ctx context.Context, dir Node, raw string) (string, bool, error) {
	name, err := NormalizeName(raw)
	if err != nil {
		r.s.log.Warn("rescan: skipping a name KumoKeep doesn't allow", "user", r.userID, "folder", dir.Path)
		return "", false, nil
	}
	if name == raw {
		return name, true, nil
	}
	unlock := r.s.lockUser(r.userID)
	defer unlock()
	if free, err := nameFree(ctx, r.s.q, r.root, r.userID, dir, name, ""); err != nil || !free {
		if err == nil {
			r.s.log.Warn("rescan: skipping a non-NFC name whose NFC form is taken", "user", r.userID, "folder", dir.Path)
		}
		return "", false, err
	}
	if err := r.root.Rename(diskPath(JoinPath(dir.Path, raw)), diskPath(JoinPath(dir.Path, name))); err != nil {
		return "", false, err
	}
	return name, true, nil
}

// still reports whether the item at p is the same one, unchanged, as fi.
func (r *rescan) still(p string, fi fs.FileInfo) bool {
	now, err := r.root.Lstat(diskPath(p))
	return err == nil && os.SameFile(fi, now) && now.Size() == fi.Size() && now.ModTime().Equal(fi.ModTime()) &&
		now.Mode().Type() == fi.Mode().Type()
}

// apply runs fn in a transaction under the user's lock, after checking that
// dir is still live at the same path, and publishes the change.
func (r *rescan) apply(ctx context.Context, dir Node, fn func(q *store.Queries, dbtx store.DBTX) (int64, error)) error {
	unlock := r.s.lockUser(r.userID)
	defer unlock()
	var seq int64
	err := r.s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
		d, err := r.s.getLive(ctx, q, dbtx, r.userID, dir.ID)
		if errors.Is(err, ErrNotFound) {
			return errRaced
		}
		if err != nil {
			return err
		}
		if d.Path != dir.Path {
			return errRaced
		}
		seq, err = fn(q, dbtx)
		return err
	})
	if errors.Is(err, errRaced) {
		r.st.Skipped++ // the next rescan sees the new state
		return nil
	}
	if err == nil && seq > 0 {
		r.s.Events.Publish(r.userID, seq)
	}
	return err
}

var errRaced = errors.New("changed during rescan")

func (r *rescan) addDir(ctx context.Context, parent Node, name string, fi fs.FileInfo) (*Node, error) {
	p := JoinPath(parent.Path, name)
	var out *Node
	err := r.apply(ctx, parent, func(q *store.Queries, _ store.DBTX) (int64, error) {
		if _, err := q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: r.userID, ParentID: nullStr(parent.ID), Name: name}); err == nil {
			return 0, errRaced
		} else if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if !r.still(p, fi) {
			return 0, errRaced
		}
		now := r.s.now()
		n, err := q.InsertNode(ctx, store.InsertNodeParams{
			ID: uuid.NewString(), UserID: r.userID, ParentID: nullStr(parent.ID), Name: name, Kind: KindDir,
			MtimeMs: fi.ModTime().UnixMilli(), Version: 1, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
		if err != nil {
			return 0, err
		}
		out = &Node{Node: n, Path: p}
		return r.s.record(ctx, q, r.userID, n.ID, "create")
	})
	if err == nil && out != nil {
		r.st.Added++
	}
	return out, err
}

// file adds a new file (prev nil) or refreshes a changed one.
func (r *rescan) file(ctx context.Context, parent Node, name string, fi fs.FileInfo, prev *store.Node) error {
	p := JoinPath(parent.Path, name)
	if r.s.now().Sub(fi.ModTime()) < RescanSettle {
		r.st.Skipped++ // possibly still being written; next time
		return nil
	}
	sum, head, err := hashFile(r.root, diskPath(p), false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // removed meanwhile; the next rescan handles it
	}
	if err != nil {
		return err
	}
	if !r.still(p, fi) {
		r.st.Skipped++
		return nil
	}
	mimeType := detectMime(name, head)
	var added, updated bool
	err = r.apply(ctx, parent, func(q *store.Queries, _ store.DBTX) (int64, error) {
		cur, err := q.GetLiveChild(ctx, store.GetLiveChildParams{UserID: r.userID, ParentID: nullStr(parent.ID), Name: name})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if prev != nil {
				return 0, errRaced
			}
		case err != nil:
			return 0, err
		case prev == nil || cur.ID != prev.ID || cur.Version != prev.Version:
			return 0, errRaced
		}
		if !r.still(p, fi) {
			return 0, errRaced
		}
		now := r.s.now().Unix()
		mtime := fi.ModTime().UnixMilli()
		if prev == nil {
			n, err := q.InsertNode(ctx, store.InsertNodeParams{
				ID: uuid.NewString(), UserID: r.userID, ParentID: nullStr(parent.ID), Name: name, Kind: KindFile,
				Size: fi.Size(), Sha256: sum, Mime: mimeType, MtimeMs: mtime, Version: 1, CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				return 0, err
			}
			added = true
			return r.s.record(ctx, q, r.userID, n.ID, "create")
		}
		if bytes.Equal(sum, prev.Sha256) && fi.Size() == prev.Size {
			// Only the timestamp changed (touch, restore from backup):
			// nothing for clients to download.
			return 0, q.SetNodeMtime(ctx, store.SetNodeMtimeParams{MtimeMs: mtime, ID: prev.ID, UserID: r.userID})
		}
		if _, err := q.UpdateNodeContent(ctx, store.UpdateNodeContentParams{
			Size: fi.Size(), Sha256: sum, Mime: mimeType, MtimeMs: mtime, UpdatedAt: now, ID: prev.ID, UserID: r.userID,
		}); err != nil {
			return 0, err
		}
		updated = true
		return r.s.record(ctx, q, r.userID, prev.ID, "update")
	})
	if added {
		r.st.Added++
	}
	if updated {
		r.st.Updated++
	}
	return err
}

// remove purges an indexed node whose disk entry is gone, or (kindChanged)
// is now something else.
func (r *rescan) remove(ctx context.Context, n Node, kindChanged bool) error {
	var parent Node
	parent.ID, parent.Path = n.ParentID.String, parentPath(n.Path)
	removed := false
	err := r.apply(ctx, parent, func(q *store.Queries, dbtx store.DBTX) (int64, error) {
		cur, err := q.GetNode(ctx, store.GetNodeParams{ID: n.ID, UserID: r.userID})
		if errors.Is(err, sql.ErrNoRows) {
			return 0, errRaced
		}
		if err != nil {
			return 0, err
		}
		if cur.Version != n.Version || cur.TrashedAt.Valid || cur.ParentID != n.ParentID || cur.Name != n.Name {
			return 0, errRaced
		}
		fi, err := r.root.Lstat(diskPath(n.Path))
		switch {
		case err == nil && !kindChanged && (fi.IsDir() || fi.Mode().IsRegular()):
			return 0, errRaced // it's back
		case err == nil && kindChanged && fi.IsDir() == n.IsDir():
			return 0, errRaced
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return 0, err
		}
		root, err := r.s.root(ctx, q, r.userID)
		if err != nil {
			return 0, err
		}
		if err := detachTrashed(ctx, dbtx, r.userID, n.ID, root.ID); err != nil {
			return 0, err
		}
		if err := q.DeleteNode(ctx, store.DeleteNodeParams{ID: n.ID, UserID: r.userID}); err != nil {
			return 0, err
		}
		removed = true
		return r.s.record(ctx, q, r.userID, n.ID, "purge")
	})
	if removed {
		r.st.Removed++
	}
	return err
}

// trash drops index entries for trashed items whose data in .trash is gone.
func (r *rescan) trash(ctx context.Context) error {
	items, err := r.s.q.ListTrash(ctx, r.userID)
	if err != nil {
		return err
	}
	for _, n := range items {
		if _, err := r.root.Lstat(trashPath(n.ID)); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			continue
		}
		unlock := r.s.lockUser(r.userID)
		// Re-check under the lock: a restore may have just moved it out.
		_, statErr := r.root.Lstat(trashPath(n.ID))
		var seq int64
		err := r.s.tx(ctx, func(q *store.Queries, dbtx store.DBTX) error {
			cur, err := q.GetNode(ctx, store.GetNodeParams{ID: n.ID, UserID: r.userID})
			if errors.Is(err, sql.ErrNoRows) || err == nil && !cur.TrashedAt.Valid || !errors.Is(statErr, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			root, err := r.s.root(ctx, q, r.userID)
			if err != nil {
				return err
			}
			if err := detachTrashed(ctx, dbtx, r.userID, n.ID, root.ID); err != nil {
				return err
			}
			if err := q.DeleteNode(ctx, store.DeleteNodeParams{ID: n.ID, UserID: r.userID}); err != nil {
				return err
			}
			seq, err = r.s.record(ctx, q, r.userID, n.ID, "purge")
			return err
		})
		unlock()
		if err != nil {
			return err
		}
		if seq > 0 {
			r.st.Removed++
			r.s.Events.Publish(r.userID, seq)
		}
	}
	return nil
}

func parentPath(p string) string {
	i := len(p) - 1
	for i > 0 && p[i] != '/' {
		i--
	}
	if i <= 0 {
		return "/"
	}
	return p[:i]
}
