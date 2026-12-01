// Package syncengine is the two-way sync algorithm (docs/ARCHITECTURE.md,
// "Sync engine"). A pass:
//
//  1. brings the mirror of the server tree up to date (snapshot, then the
//     changes feed from the stored cursor);
//  2. for each folder pair, scans the local folder, compares every path's
//     local, server and last-synced (base) state, and plans actions;
//  3. holds the pass if it would delete too much (mass-delete guard);
//  4. runs the plan, re-checking each item just before touching it.
//
// Nothing is ever overwritten blindly: uploads name the version they
// replace, downloads only replace the file the scan saw, and deletions go to
// the server trash or the desktop trash.
package syncengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/ignore"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
)

const (
	// DefaultSettle: a file modified more recently than this may still be
	// being written, so it waits for the next pass.
	DefaultSettle = 3 * time.Second
	// Mass-delete guard: a pass that would delete more than GuardMax files,
	// or at least GuardMin files and more than GuardFraction of the pair, on
	// either side, is held until the user approves it.
	GuardMax      = 50
	GuardMin      = 10
	GuardFraction = 0.2
)

var (
	ErrLocalMissing  = errors.New("the local folder is missing (unmounted disk?); sync is paused for this pair")
	ErrRemoteMissing = errors.New("the server folder is missing (moved or deleted?); sync is paused for this pair")
)

type Engine struct {
	API    *api.Client
	DB     *state.DB
	Config *config.Config
	Host   string // for conflict copy names
	Log    *slog.Logger

	Settle  time.Duration
	Workers int              // parallel transfers per pair
	Now     func() time.Time // for tests

	// OnOp, if set, is told about every change a pass makes to either side,
	// and every one that failed (err != nil). It must return quickly.
	OnOp func(Op)
}

// Op is one change made by a pass, for activity lists.
type Op struct {
	Pair string
	Kind string // upload, download, mkdir-remote, mkdir-local, conflict, move-remote, move-local, delete-remote, delete-local
	Path string // relative to the pair's folders
	From string // moves: the old path
	Err  error
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// PairResult is what a pass did for one pair.
type PairResult struct {
	Uploaded, Downloaded, Moved, Conflicts int
	DeletedLocal, DeletedRemote            int
	// Held: the mass-delete guard stopped the pass; see the pair status.
	Held bool
	// Retry: something was busy or changed meanwhile; pass again soon.
	Retry    bool
	Errors   []string
	Warnings []string
}

func (r *PairResult) count(k opKind) {
	switch k {
	case opUpload, opMkdirRemote:
		r.Uploaded++
	case opDownload, opMkdirLocal:
		r.Downloaded++
	case opMoveLocal, opMoveRemote:
		r.Moved++
	case opConflict:
		r.Conflicts++
	case opDeleteLocal:
		r.DeletedLocal++
	case opDeleteRemote:
		r.DeletedRemote++
	}
}

// Changed reports whether the pass did anything.
func (r PairResult) Changed() bool {
	return r.Uploaded+r.Downloaded+r.Moved+r.Conflicts+r.DeletedLocal+r.DeletedRemote > 0
}

// Pass syncs every pair once. It fails as a whole only if the server can't
// be reached; per-pair problems are in the results and pair status.
func (e *Engine) Pass(ctx context.Context) (map[string]*PairResult, error) {
	m, err := e.refreshRemote(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*PairResult{}
	for _, p := range e.Config.Pairs {
		res, err := e.syncPair(ctx, p, m)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			res.Errors = append(res.Errors, err.Error())
		}
		out[p.ID] = res
		if err := e.saveStatus(ctx, p, res); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (e *Engine) saveStatus(ctx context.Context, p config.Pair, res *PairResult) error {
	st, err := e.DB.Status(ctx, p.ID)
	if err != nil {
		return err
	}
	st.Error = ""
	if len(res.Errors) > 0 {
		st.Error = res.Errors[0]
		if len(res.Errors) > 1 {
			st.Error += fmt.Sprintf(" (and %d more)", len(res.Errors)-1)
		}
	} else if !res.Held {
		st.LastSyncAt = e.now()
	}
	if !res.Held {
		st.HeldLocal, st.HeldRemote = 0, 0
	}
	return e.DB.PutStatus(ctx, st)
}

func (e *Engine) syncPair(ctx context.Context, p config.Pair, m *mirror) (*PairResult, error) {
	res := &PairResult{}
	if fi, err := os.Stat(p.Local); err != nil || !fi.IsDir() {
		return res, ErrLocalMissing
	}
	root, err := os.OpenRoot(p.Local)
	if err != nil {
		return res, ErrLocalMissing
	}
	defer root.Close()
	base, err := e.DB.Base(ctx, p.ID)
	if err != nil {
		return res, err
	}

	remoteRoot, ok := m.find(p.Remote)
	if !ok {
		if len(base) > 0 {
			return res, ErrRemoteMissing // never read a missing folder as "delete everything"
		}
		if remoteRoot, err = e.makeRemoteRoot(ctx, m, p.Remote); err != nil {
			return res, err
		}
	} else if !remoteRoot.IsDir() {
		return res, ErrRemoteMissing
	}
	view := m.under(remoteRoot.ID)

	matcher, err := e.loadIgnore(ctx, root, view)
	if err != nil {
		return res, err
	}
	excluded := map[string]bool{}
	for _, x := range e.Config.Excluded(p) {
		excluded[x] = true
	}
	skip := func(path string, isDir bool) bool {
		for x := range excluded {
			if path == x || under(path, x) {
				return true
			}
		}
		return matcher.Ignored(path, isDir)
	}
	for path, n := range view {
		if skip(path, n.IsDir()) {
			delete(view, path)
		}
	}
	for path, b := range base {
		if skip(path, b.IsDir()) { // newly ignored: stop tracking, touch nothing
			if err := e.DB.DeleteBase(ctx, p.ID, path); err != nil {
				return res, err
			}
			delete(base, path)
		}
	}

	settle := e.Settle
	if settle == 0 {
		settle = DefaultSettle
	}
	scan, err := scanLocal(ctx, root, matcher, excluded, base, settle, e.now())
	if err != nil {
		return res, err
	}
	res.Warnings = scan.warnings
	res.Retry = scan.busy

	pl := makePlan(base, scan, view)
	if held, err := e.guard(ctx, p, pl); err != nil || held {
		res.Held = held
		return res, err
	}

	ids := map[string]string{"": remoteRoot.ID}
	for path, n := range view {
		if n.IsDir() {
			ids[path] = n.ID
		}
	}
	x := &executor{e: e, pair: p, root: root, scan: scan, ignore: matcher, ids: ids, res: res}
	x.run(ctx, pl.ops)

	// Conflict copies the user has dealt with (deleted or renamed) are done.
	conflicts, err := e.DB.Conflicts(ctx, p.ID)
	if err != nil {
		return res, err
	}
	for _, c := range conflicts {
		if _, err := root.Lstat(c.ConflictPath); errors.Is(err, fs.ErrNotExist) {
			e.DB.RemoveConflict(ctx, p.ID, c.ConflictPath)
		}
	}
	return res, ctx.Err()
}

// guard holds a pass that deletes too much, unless the user approved it.
func (e *Engine) guard(ctx context.Context, p config.Pair, pl *plan) (bool, error) {
	tooMany := func(n int) bool {
		return n > GuardMax || n >= GuardMin && float64(n) > GuardFraction*float64(pl.baseFiles)
	}
	if !tooMany(pl.localDeletes) && !tooMany(pl.remoteDeletes) {
		return false, nil
	}
	st, err := e.DB.Status(ctx, p.ID)
	if err != nil {
		return false, err
	}
	if st.AllowDeletes {
		st.AllowDeletes = false
		st.HeldLocal, st.HeldRemote = 0, 0
		e.Log.Info("mass delete approved", "pair", p.ID, "local", pl.localDeletes, "remote", pl.remoteDeletes)
		return false, e.DB.PutStatus(ctx, st)
	}
	st.HeldLocal, st.HeldRemote = pl.localDeletes, pl.remoteDeletes
	e.Log.Warn("mass delete held for approval", "pair", p.ID, "local", pl.localDeletes, "remote", pl.remoteDeletes)
	return true, e.DB.PutStatus(ctx, st)
}

// makeRemoteRoot creates a pair's server folder (and its parents) on its
// first sync.
func (e *Engine) makeRemoteRoot(ctx context.Context, m *mirror, remote string) (state.Node, error) {
	n, ok := m.find("/")
	if !ok {
		return state.Node{}, ErrRemoteMissing
	}
	cur := ""
	for _, name := range strings.Split(strings.Trim(remote, "/"), "/") {
		cur += "/" + name
		if c, ok := m.find(cur); ok {
			n = c
			continue
		}
		made, err := e.API.Mkdir(ctx, n.ID, name)
		if err != nil {
			return state.Node{}, err
		}
		n = toState(made)
		m.nodes[n.ID] = n
		m.children[n.ParentID] = append(m.children[n.ParentID], n.ID)
	}
	return n, nil
}

// loadIgnore reads the pair's .kumokeepignore, from the local folder or,
// before it has been downloaded, from the server.
func (e *Engine) loadIgnore(ctx context.Context, root *os.Root, view map[string]state.Node) (*ignore.Matcher, error) {
	b, err := root.ReadFile(ignore.File)
	if err == nil {
		return ignore.New(bytes.NewReader(b)), nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	n, ok := view[ignore.File]
	if !ok || n.IsDir() || n.Size > 1<<20 {
		return ignore.New(nil), nil
	}
	body, err := e.API.Download(ctx, n.ID)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err = io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return nil, err
	}
	return ignore.New(bytes.NewReader(b)), nil
}
