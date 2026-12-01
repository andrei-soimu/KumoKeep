package syncengine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/ignore"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/trash"
)

// errBusy means the local item changed since the scan; the next pass
// looks again.
var errBusy = errors.New("changed while syncing; will retry")

// errNoSpace means a download doesn't fit on the local disk.
var errNoSpace = errors.New("not enough free disk space")

// executor runs one pair's plan.
type executor struct {
	e      *Engine
	pair   config.Pair
	root   *os.Root
	scan   *localScan
	ignore *ignore.Matcher

	mu  sync.Mutex
	ids map[string]string // relative path → server node id ("" = pair root)
	res *PairResult
}

func (x *executor) run(ctx context.Context, ops []*op) {
	i := 0
	for i < len(ops) {
		// Transfers run in parallel; everything else in order.
		if phase(ops[i].kind) != 2 {
			x.do(ctx, ops[i])
			i++
			continue
		}
		j := i
		for j < len(ops) && phase(ops[j].kind) == 2 {
			j++
		}
		sem := make(chan struct{}, max(1, x.e.Workers))
		var wg sync.WaitGroup
		for _, o := range ops[i:j] {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer func() { <-sem; wg.Done() }()
				x.do(ctx, o)
			}()
		}
		wg.Wait()
		i = j
	}
}

func (x *executor) do(ctx context.Context, o *op) {
	if ctx.Err() != nil {
		return
	}
	var err error
	switch o.kind {
	case opRecord:
		err = x.record(ctx, o)
	case opForget:
		err = x.e.DB.DeleteBase(ctx, x.pair.ID, o.path)
	case opMkdirRemote:
		err = x.mkdirRemote(ctx, o)
	case opMkdirLocal:
		err = x.mkdirLocal(ctx, o)
	case opUpload:
		err = x.upload(ctx, o)
	case opDownload:
		err = x.download(ctx, o)
	case opConflict:
		err = x.conflict(ctx, o)
	case opMoveRemote:
		err = x.moveRemote(ctx, o)
	case opMoveLocal:
		err = x.moveLocal(ctx, o)
	case opDeleteRemote:
		err = x.deleteRemote(ctx, o)
	case opDeleteLocal:
		err = x.deleteLocal(ctx, o)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if err == nil {
		x.res.count(o.kind)
		x.e.Log.Info(o.kind.String(), "pair", x.pair.ID, "path", o.path, "from", o.from)
		x.report(o, nil)
		return
	}
	if ctx.Err() != nil {
		return
	}
	if transient(err) {
		x.res.Retry = true
		x.e.Log.Info(o.kind.String()+" postponed", "pair", x.pair.ID, "path", o.path, "reason", err)
		return
	}
	x.res.Errors = append(x.res.Errors, fmt.Sprintf("%s %s: %v", o.kind, o.path, err))
	x.e.Log.Warn(o.kind.String()+" failed", "pair", x.pair.ID, "path", o.path, "err", err)
	x.report(o, err)
}

// report tells Engine.OnOp about a change (bookkeeping ops aren't changes).
func (x *executor) report(o *op, err error) {
	if x.e.OnOp == nil || o.kind == opRecord || o.kind == opForget {
		return
	}
	x.e.OnOp(Op{Pair: x.pair.ID, Kind: o.kind.String(), Path: o.path, From: o.from, Err: err})
}

// transient errors resolve themselves on the next pass, which sees the
// newer state.
func transient(err error) bool {
	return errors.Is(err, errBusy) || api.IsCode(err, "version_conflict") || api.IsCode(err, "name_taken") ||
		api.IsCode(err, "not_found") || api.IsCode(err, "checksum_mismatch") || api.IsCode(err, "upload_busy")
}

func (x *executor) parentID(p string) (string, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	id, ok := x.ids[parentRel(p)]
	return id, ok && id != ""
}

func (x *executor) setID(p, id string) {
	x.mu.Lock()
	x.ids[p] = id
	x.mu.Unlock()
}

func (x *executor) putBase(ctx context.Context, e state.Entry) error {
	return x.e.DB.PutBase(ctx, x.pair.ID, e)
}

func dirEntry(p string, n state.Node) state.Entry {
	return state.Entry{Path: p, Kind: "dir", NodeID: n.ID, Version: n.Version}
}

func (x *executor) record(ctx context.Context, o *op) error {
	if o.local.IsDir() {
		return x.putBase(ctx, dirEntry(o.path, *o.remote))
	}
	return x.putBase(ctx, state.Entry{Path: o.path, Kind: "file", Size: o.local.Size, MtimeNs: o.local.MtimeNs,
		SHA256: o.local.SHA256, NodeID: o.remote.ID, Version: o.remote.Version})
}

// unchanged checks that the local item is still what the scan saw.
func (x *executor) unchanged(p string, it *localItem) error {
	now, err := x.root.Lstat(p)
	if err != nil {
		return errBusy
	}
	if it.IsDir() {
		if !now.IsDir() {
			return errBusy
		}
		return x.treeUnchanged(p)
	}
	if !sameStat(it.info, now) {
		return errBusy
	}
	return nil
}

// treeUnchanged checks that a folder holds exactly what the scan saw, so
// deleting it can't take a file created since.
func (x *executor) treeUnchanged(dir string) error {
	f, err := x.root.Open(dir)
	if err != nil {
		return errBusy
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return errBusy
	}
	for _, e := range entries {
		p := joinRel(dir, e.Name())
		fi, err := e.Info()
		if err != nil {
			return errBusy
		}
		if x.ignore.Ignored(p, fi.IsDir()) {
			continue
		}
		it, ok := x.scan.items[p]
		if !ok || it.IsDir() != fi.IsDir() {
			return errBusy
		}
		if it.IsDir() {
			if err := x.treeUnchanged(p); err != nil {
				return err
			}
		} else if !sameStat(it.info, fi) {
			return errBusy
		}
	}
	return nil
}

func (x *executor) trashLocal(p string, it *localItem) error {
	if err := x.unchanged(p, it); err != nil {
		return err
	}
	return trash.Move(filepath.Join(x.pair.Local, filepath.FromSlash(p)))
}

func (x *executor) trashRemote(ctx context.Context, n *state.Node) error {
	err := x.e.API.Trash(ctx, n.ID, n.Version)
	if api.IsCode(err, "not_found") {
		return nil // already gone
	}
	return err
}

func (x *executor) mkdirRemote(ctx context.Context, o *op) error {
	parent, ok := x.parentID(o.path)
	if !ok {
		return errBusy // the parent couldn't be created; next pass
	}
	if o.replace && o.remote != nil {
		if err := x.trashRemote(ctx, o.remote); err != nil {
			return err
		}
	}
	n, err := x.e.API.Mkdir(ctx, parent, baseName(o.path))
	if err != nil {
		return err
	}
	x.setID(o.path, n.ID)
	return x.putBase(ctx, dirEntry(o.path, toState(n)))
}

func (x *executor) mkdirLocal(ctx context.Context, o *op) error {
	if o.replace && o.local != nil {
		if err := x.trashLocal(o.path, o.local); err != nil {
			return err
		}
	}
	if err := x.root.Mkdir(o.path, 0o777); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if fi, err := x.root.Lstat(o.path); err != nil || !fi.IsDir() {
		return errBusy
	}
	x.setID(o.path, o.remote.ID)
	return x.putBase(ctx, dirEntry(o.path, *o.remote))
}

func (x *executor) upload(ctx context.Context, o *op) error {
	parent, ok := x.parentID(o.path)
	if !ok {
		return errBusy
	}
	f, err := x.root.Open(o.path)
	if err != nil {
		return errBusy
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !sameStat(o.local.info, fi) {
		return errBusy
	}
	baseVersion := int64(0)
	if o.remote != nil {
		if o.replace {
			if err := x.trashRemote(ctx, o.remote); err != nil {
				return err
			}
		} else {
			baseVersion = o.remote.Version
		}
	}
	id, version, err := x.e.API.Upload(ctx, api.Upload{
		ParentID: parent, Name: baseName(o.path), BaseVersion: baseVersion, SHA256: o.local.SHA256,
		MtimeMs: o.local.MtimeNs / 1e6, Size: o.local.Size, Body: f,
	})
	if err != nil {
		return err
	}
	x.setID(o.path, id)
	// The scanned state is what was sent: if the file changed during the
	// upload, the server rejected it (checksum) or the next scan sees it.
	return x.putBase(ctx, state.Entry{Path: o.path, Kind: "file", Size: o.local.Size, MtimeNs: o.local.MtimeNs,
		SHA256: o.local.SHA256, NodeID: id, Version: version})
}

func (x *executor) download(ctx context.Context, o *op) error {
	if o.replace && o.local != nil {
		if err := x.trashLocal(o.path, o.local); err != nil {
			return err
		}
		o.local = nil
	}
	fi, err := x.fetch(ctx, *o.remote, o.path, o.local)
	if err != nil {
		return err
	}
	return x.putBase(ctx, state.Entry{Path: o.path, Kind: "file", Size: fi.Size(), MtimeNs: fi.ModTime().UnixNano(),
		SHA256: o.remote.SHA256, NodeID: o.remote.ID, Version: o.remote.Version})
}

// fetch downloads a file next to its destination, verifies it and renames
// it into place, if the destination is still as expected (absent, or the
// scanned item).
func (x *executor) fetch(ctx context.Context, r state.Node, p string, expect *localItem) (fs.FileInfo, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(x.pair.Local, &st); err == nil {
		if free := int64(st.Bavail) * st.Bsize; free < r.Size+64<<20 {
			return nil, errNoSpace
		}
	}
	rnd := make([]byte, 6)
	rand.Read(rnd)
	tmp := joinRel(parentRel(p), ignore.TempPrefix+hex.EncodeToString(rnd)+".part")
	f, err := x.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return nil, err
	}
	done := false
	defer func() {
		if !done {
			f.Close()
			x.root.Remove(tmp)
		}
	}()
	body, err := x.e.API.Download(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), body)
	body.Close()
	if err != nil {
		return nil, err
	}
	if r.SHA256 != "" && hex.EncodeToString(h.Sum(nil)) != r.SHA256 {
		return nil, errBusy // changed on the server meanwhile
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	mtime := time.UnixMilli(r.MtimeMs)
	if err := x.root.Chtimes(tmp, mtime, mtime); err != nil {
		return nil, err
	}
	now, err := x.root.Lstat(p)
	switch {
	case expect == nil && !errors.Is(err, fs.ErrNotExist):
		return nil, errBusy // something appeared at the destination
	case expect != nil && (err != nil || !sameStat(expect.info, now)):
		return nil, errBusy // edited locally meanwhile
	}
	if err := x.root.Rename(tmp, p); err != nil {
		return nil, err
	}
	done = true
	return x.root.Lstat(p)
}

// conflict keeps both versions: the local one is renamed aside (and
// uploaded by the next pass), the server one takes the name.
func (x *executor) conflict(ctx context.Context, o *op) error {
	if err := x.unchanged(o.path, o.local); err != nil {
		return err
	}
	dir, name := parentRel(o.path), baseName(o.path)
	var aside string
	for i := 1; ; i++ {
		aside = joinRel(dir, conflictName(name, x.e.Host, x.e.now(), i))
		if _, err := x.root.Lstat(aside); errors.Is(err, fs.ErrNotExist) {
			break
		}
		if i > 100 {
			return errors.New("no free name for the conflict copy")
		}
	}
	if err := x.root.Rename(o.path, aside); err != nil {
		return err
	}
	if err := x.e.DB.AddConflict(ctx, state.Conflict{Pair: x.pair.ID, Path: o.path, ConflictPath: aside, CreatedAt: x.e.now()}); err != nil {
		return err
	}
	x.e.Log.Warn("conflict: kept both versions", "pair", x.pair.ID, "path", o.path, "local_copy", aside)
	if o.remote.IsDir() {
		return x.mkdirLocal(ctx, &op{kind: opMkdirLocal, path: o.path, remote: o.remote})
	}
	return x.download(ctx, &op{kind: opDownload, path: o.path, remote: o.remote})
}

func (x *executor) moveRemote(ctx context.Context, o *op) error {
	parent, ok := x.parentID(o.path)
	if !ok {
		return errBusy
	}
	if err := x.unchanged(o.path, o.local); err != nil {
		return err
	}
	n, err := x.e.API.Move(ctx, o.remote.ID, parent, baseName(o.path), o.remote.Version)
	if err != nil {
		return err
	}
	x.setID(o.path, n.ID)
	if err := x.e.DB.DeleteBase(ctx, x.pair.ID, o.from); err != nil {
		return err
	}
	return x.putBase(ctx, state.Entry{Path: o.path, Kind: "file", Size: o.local.Size, MtimeNs: o.local.MtimeNs,
		SHA256: o.local.SHA256, NodeID: n.ID, Version: n.Version})
}

func (x *executor) moveLocal(ctx context.Context, o *op) error {
	if err := x.unchanged(o.from, o.local); err != nil {
		return err
	}
	if _, err := x.root.Lstat(o.path); !errors.Is(err, fs.ErrNotExist) {
		return errBusy
	}
	if err := x.root.Rename(o.from, o.path); err != nil {
		return err
	}
	if err := x.e.DB.DeleteBase(ctx, x.pair.ID, o.from); err != nil {
		return err
	}
	return x.putBase(ctx, state.Entry{Path: o.path, Kind: "file", Size: o.local.Size, MtimeNs: o.local.MtimeNs,
		SHA256: o.local.SHA256, NodeID: o.remote.ID, Version: o.remote.Version})
}

func (x *executor) deleteRemote(ctx context.Context, o *op) error {
	if err := x.trashRemote(ctx, o.remote); err != nil {
		return err
	}
	return x.e.DB.DeleteBase(ctx, x.pair.ID, o.path)
}

func (x *executor) deleteLocal(ctx context.Context, o *op) error {
	if err := x.trashLocal(o.path, o.local); err != nil {
		return err
	}
	return x.e.DB.DeleteBase(ctx, x.pair.ID, o.path)
}
