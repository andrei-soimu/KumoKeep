package syncengine

import (
	"context"
	"strings"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
)

// mirror is the account's server tree as last fetched.
type mirror struct {
	nodes    map[string]state.Node
	children map[string][]string // parent id → child ids
	rootID   string
}

func newMirror(nodes map[string]state.Node) *mirror {
	m := &mirror{nodes: nodes, children: map[string][]string{}}
	for id, n := range nodes {
		if n.ParentID == "" {
			m.rootID = id
		} else {
			m.children[n.ParentID] = append(m.children[n.ParentID], id)
		}
	}
	return m
}

// find returns the node at a server path ("/", "/Notes").
func (m *mirror) find(p string) (state.Node, bool) {
	n, ok := m.nodes[m.rootID]
	if !ok {
		return state.Node{}, false
	}
	for _, name := range strings.Split(strings.Trim(p, "/"), "/") {
		if name == "" {
			continue
		}
		found := false
		for _, id := range m.children[n.ID] {
			if c := m.nodes[id]; c.Name == name {
				n, found = c, true
				break
			}
		}
		if !found {
			return state.Node{}, false
		}
	}
	return n, true
}

// under lists everything below folder id, keyed by path relative to it.
func (m *mirror) under(id string) map[string]state.Node {
	out := map[string]state.Node{}
	var walk func(id, rel string)
	walk = func(id, rel string) {
		for _, cid := range m.children[id] {
			c := m.nodes[cid]
			p := joinRel(rel, c.Name)
			out[p] = c
			if c.IsDir() {
				walk(cid, p)
			}
		}
	}
	walk(id, "")
	return out
}

func toState(n api.Node) state.Node {
	s := state.Node{ID: n.ID, Name: n.Name, Kind: n.Kind, Size: n.Size, SHA256: n.SHA256, MtimeMs: n.MtimeMs, Version: n.Version}
	if n.ParentID != nil {
		s.ParentID = *n.ParentID
	}
	return s
}

// refreshRemote brings the mirror up to date: a full snapshot the first
// time (or after the server pruned past our cursor), then the changes feed.
func (e *Engine) refreshRemote(ctx context.Context) (*mirror, error) {
	cursor, ok, err := e.DB.Cursor(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		if cursor, err = e.snapshotAll(ctx); err != nil {
			return nil, err
		}
	}
	nodes, err := e.DB.RemoteNodes(ctx)
	if err != nil {
		return nil, err
	}
	for {
		page, err := e.API.Changes(ctx, cursor)
		if api.IsCode(err, "cursor_expired") {
			e.Log.Info("server journal was pruned past our position; taking a fresh snapshot")
			if cursor, err = e.snapshotAll(ctx); err != nil {
				return nil, err
			}
			if nodes, err = e.DB.RemoteNodes(ctx); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		u := state.RemoteUpdate{Cursor: page.Cursor}
		var appeared []string
		for _, c := range page.Changes {
			if c.Deleted || c.Node == nil {
				u.Deletes = append(u.Deletes, c.ID)
				continue
			}
			n := toState(*c.Node)
			if _, known := nodes[n.ID]; !known && n.IsDir() && n.Version > 1 {
				// A folder that wasn't in view but isn't new either
				// (restored from the trash): its contents aren't in the
				// feed, so list them. New folders (version 1) are empty.
				appeared = append(appeared, n.ID)
			}
			u.Upserts = append(u.Upserts, n)
			nodes[n.ID] = n
		}
		deleteSubtrees(nodes, u.Deletes)
		for _, id := range appeared {
			sub, err := e.snapshotSubtree(ctx, id)
			if api.IsCode(err, "not_found") {
				continue // gone again; a later change says so
			}
			if err != nil {
				return nil, err
			}
			for _, n := range sub {
				u.Upserts = append(u.Upserts, n)
				nodes[n.ID] = n
			}
		}
		if len(page.Changes) > 0 || page.Cursor != cursor {
			if err := e.DB.ApplyRemote(ctx, u); err != nil {
				return nil, err
			}
		}
		cursor = page.Cursor
		if !page.HasMore {
			break
		}
	}
	return newMirror(nodes), nil
}

// deleteSubtrees removes nodes and everything under them.
func deleteSubtrees(nodes map[string]state.Node, ids []string) {
	if len(ids) == 0 {
		return
	}
	children := map[string][]string{}
	for id, n := range nodes {
		children[n.ParentID] = append(children[n.ParentID], id)
	}
	for len(ids) > 0 {
		id := ids[len(ids)-1]
		ids = append(ids[:len(ids)-1], children[id]...)
		delete(nodes, id)
	}
}

// snapshotAll replaces the mirror with a full listing and returns its cursor.
func (e *Engine) snapshotAll(ctx context.Context) (int64, error) {
	var all []state.Node
	var cursor int64
	token := ""
	for first := true; first || token != ""; first = false {
		page, err := e.API.Snapshot(ctx, "", token)
		if err != nil {
			return 0, err
		}
		if first {
			cursor = page.Cursor
		}
		for _, n := range page.Nodes {
			all = append(all, toState(n))
		}
		token = ""
		if page.NextPageToken != nil {
			token = *page.NextPageToken
		}
	}
	return cursor, e.DB.ApplyRemote(ctx, state.RemoteUpdate{Reset: true, Upserts: all, Cursor: cursor})
}

func (e *Engine) snapshotSubtree(ctx context.Context, id string) ([]state.Node, error) {
	var out []state.Node
	token := ""
	for first := true; first || token != ""; first = false {
		page, err := e.API.Snapshot(ctx, id, token)
		if err != nil {
			return nil, err
		}
		for _, n := range page.Nodes {
			out = append(out, toState(n))
		}
		token = ""
		if page.NextPageToken != nil {
			token = *page.NextPageToken
		}
	}
	return out, nil
}
