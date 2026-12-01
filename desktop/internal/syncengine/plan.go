package syncengine

import (
	"sort"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
)

type opKind int

const (
	opRecord       opKind = iota // both sides agree: store it as the new base
	opForget                     // gone on both sides: drop the base entry
	opMkdirRemote                // create the folder on the server
	opMkdirLocal                 // create the folder locally
	opUpload                     // send the local file
	opDownload                   // fetch the server file
	opConflict                   // both changed: rename the local copy aside, then download
	opMoveRemote                 // renamed locally: move the server file too
	opMoveLocal                  // renamed on the server: move the local file too
	opDeleteRemote               // deleted locally: move to the server trash
	opDeleteLocal                // deleted on the server: move to the desktop trash
)

var opNames = map[opKind]string{
	opRecord: "record", opForget: "forget", opMkdirRemote: "mkdir-remote", opMkdirLocal: "mkdir-local",
	opUpload: "upload", opDownload: "download", opConflict: "conflict", opMoveRemote: "move-remote",
	opMoveLocal: "move-local", opDeleteRemote: "delete-remote", opDeleteLocal: "delete-local",
}

func (k opKind) String() string { return opNames[k] }

type op struct {
	kind   opKind
	path   string
	from   string       // moves: the old path
	local  *localItem   // at path (at from, for moves)
	remote *state.Node  // at path
	base   *state.Entry // at path (at from, for moves)
	// replace: the target side has an item of another kind at path, which
	// is moved to its trash first.
	replace bool
}

// plan is what one pass will do for a pair.
type plan struct {
	ops []*op
	// Deletions the mass-delete guard would hold back, in files.
	localDeletes, remoteDeletes int
	baseFiles                   int
}

type side int

const (
	absent side = iota
	same
	added
	changed
	deleted
)

type planner struct {
	base   map[string]state.Entry
	local  *localScan
	remote map[string]state.Node
	ops    map[string]*op
	// movedFrom marks paths a move leaves empty; gone marks paths deleted
	// together with a folder above them.
	movedFrom, gone map[string]bool
}

// makePlan compares base, local and remote state path by path.
func makePlan(base map[string]state.Entry, local *localScan, remote map[string]state.Node) *plan {
	pl := &planner{base: base, local: local, remote: remote, ops: map[string]*op{}, movedFrom: map[string]bool{}, gone: map[string]bool{}}
	paths := map[string]bool{}
	for p := range base {
		paths[p] = true
	}
	for p := range local.items {
		paths[p] = true
	}
	for p := range remote {
		paths[p] = true
	}
	for p := range paths {
		if local.keep[p] {
			continue // busy or unsupported locally: leave this path alone
		}
		pl.decide(p)
	}
	pl.detectMoves()
	pl.collapseFolders()

	out := &plan{}
	for _, o := range pl.ops {
		out.ops = append(out.ops, o)
	}
	for p, b := range base {
		if b.IsDir() {
			continue
		}
		out.baseFiles++
		if o := pl.deleting(p); o != nil {
			if o.kind == opDeleteLocal {
				out.localDeletes++
			} else {
				out.remoteDeletes++
			}
		}
	}
	sortOps(out.ops)
	return out
}

// deleting returns the delete op that removes p (itself or a folder above).
func (pl *planner) deleting(p string) *op {
	for q := p; ; q = parentRel(q) {
		if o := pl.ops[q]; o != nil && (o.kind == opDeleteLocal || o.kind == opDeleteRemote) {
			return o
		}
		if q == "" {
			return nil
		}
	}
}

func (pl *planner) localSide(l *localItem, b *state.Entry) side {
	switch {
	case l == nil && b == nil:
		return absent
	case l == nil:
		return deleted
	case b == nil:
		return added
	case l.Kind != b.Kind:
		return changed
	case l.IsDir() || l.SHA256 == b.SHA256 && l.Size == b.Size:
		return same
	}
	return changed
}

func (pl *planner) remoteSide(r *state.Node, b *state.Entry) side {
	switch {
	case r == nil && b == nil:
		return absent
	case r == nil:
		return deleted
	case b == nil:
		return added
	case r.Kind != b.Kind || r.ID != b.NodeID && !r.IsDir():
		return changed
	case r.IsDir() || r.SHA256 == b.SHA256:
		return same
	}
	return changed
}

func (pl *planner) add(kind opKind, p string, l *localItem, r *state.Node, b *state.Entry) *op {
	o := &op{kind: kind, path: p, local: l, remote: r, base: b}
	pl.ops[p] = o
	return o
}

func (pl *planner) decide(p string) {
	var l *localItem
	var r *state.Node
	var b *state.Entry
	if it, ok := pl.local.items[p]; ok {
		l = it
	}
	if n, ok := pl.remote[p]; ok {
		r = &n
	}
	if e, ok := pl.base[p]; ok {
		b = &e
	}
	ls, rs := pl.localSide(l, b), pl.remoteSide(r, b)

	create := func(remoteSide bool, replace bool) {
		var o *op
		switch {
		case remoteSide && l.IsDir():
			o = pl.add(opMkdirRemote, p, l, r, b)
		case remoteSide:
			o = pl.add(opUpload, p, l, r, b)
		case r.IsDir():
			o = pl.add(opMkdirLocal, p, l, r, b)
		default:
			o = pl.add(opDownload, p, l, r, b)
		}
		o.replace = replace
	}

	switch {
	case l == nil && r == nil:
		if b != nil {
			pl.add(opForget, p, nil, nil, b)
		}

	case r == nil: // only local
		if ls == same {
			pl.add(opDeleteLocal, p, l, nil, b) // deleted on the server
		} else {
			create(true, false) // new, or edited locally (an edit wins over a delete)
		}

	case l == nil: // only remote
		if rs == same {
			pl.add(opDeleteRemote, p, nil, r, b) // deleted locally
		} else {
			create(false, false)
		}

	case l.Kind == r.Kind && l.IsDir():
		if b == nil || b.NodeID != r.ID || b.Kind != "dir" {
			pl.add(opRecord, p, l, r, b)
		}

	case l.Kind == r.Kind: // two files
		switch {
		case ls == same && rs == same:
			if l.MtimeNs != b.MtimeNs || r.Version != b.Version || r.ID != b.NodeID {
				pl.add(opRecord, p, l, r, b) // touched, or a version bump without new content
			}
		case ls == same:
			create(false, false)
		case rs == same:
			create(true, false)
		case l.SHA256 == r.SHA256:
			pl.add(opRecord, p, l, r, b) // same change on both sides
		default:
			pl.add(opConflict, p, l, r, b)
		}

	default: // a file on one side, a folder on the other
		switch {
		case ls == same:
			create(false, true)
		case rs == same:
			create(true, true)
		default:
			pl.add(opConflict, p, l, r, b)
		}
	}
}

// detectMoves turns a delete plus an identical new file elsewhere into a
// move, so renames don't re-transfer content.
func (pl *planner) detectMoves() {
	// Local renames: a file deleted locally (unchanged on the server) and a
	// new local file with the same content.
	gone := map[string][]*op{}
	for _, o := range pl.ops {
		if o.kind == opDeleteRemote && o.base != nil && !o.base.IsDir() {
			gone[o.base.SHA256] = append(gone[o.base.SHA256], o)
		}
	}
	for _, o := range sortedOps(pl.ops) {
		if o.kind != opUpload || o.replace || o.remote != nil || o.base != nil {
			continue
		}
		cands := gone[o.local.SHA256]
		if len(cands) == 0 {
			continue
		}
		del := cands[0]
		gone[o.local.SHA256] = cands[1:]
		pl.ops[o.path] = &op{kind: opMoveRemote, path: o.path, from: del.path, local: o.local, remote: del.remote, base: del.base}
		delete(pl.ops, del.path)
		pl.movedFrom[del.path] = true
	}

	// Server renames: the same node at a new path, unchanged locally.
	left := map[string]*op{}
	for _, o := range pl.ops {
		if o.kind == opDeleteLocal && o.base != nil && !o.base.IsDir() {
			left[o.base.NodeID] = o
		}
	}
	for _, o := range sortedOps(pl.ops) {
		if o.kind != opDownload || o.replace || o.local != nil || o.base != nil {
			continue
		}
		del, ok := left[o.remote.ID]
		if !ok || del.base.SHA256 != o.remote.SHA256 {
			continue
		}
		delete(left, o.remote.ID)
		pl.ops[o.path] = &op{kind: opMoveLocal, path: o.path, from: del.path, local: del.local, remote: o.remote, base: del.base}
		delete(pl.ops, del.path)
		pl.movedFrom[del.path] = true
	}
}

// collapseFolders handles deleted folders, deepest first. A folder is
// deleted as a whole (one trash entry) when nothing inside it survives;
// otherwise it is kept (or recreated) for what does: an edit inside a
// deleted folder wins over the delete.
func (pl *planner) collapseFolders() {
	var dirs []*op
	for _, o := range pl.ops {
		if (o.kind == opDeleteRemote || o.kind == opDeleteLocal) && o.base != nil && o.base.IsDir() {
			dirs = append(dirs, o)
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return depth(dirs[i].path) > depth(dirs[j].path) })
	for _, d := range dirs {
		var inside []string
		survives := false
		check := func(q string) {
			if !under(q, d.path) {
				return
			}
			inside = append(inside, q)
			if d.kind == opDeleteRemote && pl.onServerAfter(q) || d.kind == opDeleteLocal && pl.localAfter(q) {
				survives = true
			}
		}
		for q := range pl.base {
			check(q)
		}
		for q := range pl.remote {
			check(q)
		}
		for q := range pl.local.items {
			check(q)
		}
		for q := range pl.local.keep {
			check(q)
		}
		switch {
		case !survives:
			for _, q := range inside {
				pl.gone[q] = true
				if o := pl.ops[q]; o != nil && (o.kind == d.kind || o.kind == opForget) {
					delete(pl.ops, q) // removed with the folder
				}
			}
		case d.kind == opDeleteRemote: // deleted locally, but something inside changed on the server
			pl.ops[d.path] = &op{kind: opMkdirLocal, path: d.path, remote: d.remote, base: d.base}
		default: // deleted on the server, but something inside changed locally
			pl.ops[d.path] = &op{kind: opMkdirRemote, path: d.path, local: d.local, base: d.base}
		}
	}
}

// onServerAfter reports whether q will exist on the server after the pass.
func (pl *planner) onServerAfter(q string) bool {
	if pl.movedFrom[q] || pl.gone[q] {
		return false
	}
	o := pl.ops[q]
	if o == nil {
		_, ok := pl.remote[q]
		return ok
	}
	switch o.kind {
	case opDeleteRemote, opForget:
		return false
	case opUpload, opMkdirRemote, opMoveRemote, opConflict, opRecord:
		return true
	}
	return o.remote != nil
}

// localAfter reports whether q will exist locally after the pass.
func (pl *planner) localAfter(q string) bool {
	if pl.local.keep[q] {
		return true
	}
	if pl.movedFrom[q] || pl.gone[q] {
		return false
	}
	o := pl.ops[q]
	if o == nil {
		_, ok := pl.local.items[q]
		return ok
	}
	switch o.kind {
	case opDeleteLocal, opForget:
		return false
	case opDownload, opMkdirLocal, opMoveLocal, opConflict, opRecord:
		return true
	}
	return o.local != nil
}

func sortedOps(m map[string]*op) []*op {
	out := make([]*op, 0, len(m))
	for _, o := range m {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out
}

// phase orders execution: folders first (top-down), then moves, transfers,
// deletions (bottom-up) and bookkeeping.
func phase(k opKind) int {
	switch k {
	case opMkdirRemote, opMkdirLocal:
		return 0
	case opMoveRemote, opMoveLocal:
		return 1
	case opUpload, opDownload, opConflict:
		return 2
	case opDeleteRemote, opDeleteLocal:
		return 3
	}
	return 4
}

func sortOps(ops []*op) {
	sort.SliceStable(ops, func(i, j int) bool {
		a, b := ops[i], ops[j]
		if pa, pb := phase(a.kind), phase(b.kind); pa != pb {
			return pa < pb
		}
		if phase(a.kind) == 3 && depth(a.path) != depth(b.path) {
			return depth(a.path) > depth(b.path)
		}
		if phase(a.kind) == 2 && a.remote != nil && b.remote != nil && a.remote.MtimeMs != b.remote.MtimeMs {
			return a.remote.MtimeMs > b.remote.MtimeMs // newest first (photos)
		}
		return a.path < b.path
	})
}
