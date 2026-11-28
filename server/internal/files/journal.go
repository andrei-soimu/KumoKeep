package files

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

const (
	DefaultPageSize = 500
	MaxPageSize     = 1000
)

func clampLimit(n int) int {
	if n <= 0 {
		return DefaultPageSize
	}
	return min(n, MaxPageSize)
}

// CurrentCursor is the user's latest journal position.
func (s *Service) CurrentCursor(ctx context.Context, userID string) (int64, error) {
	return s.q.CurrentCursor(ctx, userID)
}

// SnapshotPage is one page of a subtree listing.
type SnapshotPage struct {
	Nodes []Node
	// Cursor is the journal position taken before the first page was read.
	// After the last page, the client continues with Changes(Cursor): any
	// change made while paging is replayed there.
	Cursor        int64
	NextPageToken string // empty on the last page
}

// Snapshot lists the live subtree rooted at start (inclusive), in pages.
// Pass pageToken "" for the first page.
func (s *Service) Snapshot(ctx context.Context, userID string, start Node, pageToken string, limit int) (SnapshotPage, error) {
	limit = clampLimit(limit)
	cursor, after := int64(0), ""
	if pageToken == "" {
		var err error
		if cursor, err = s.q.CurrentCursor(ctx, userID); err != nil {
			return SnapshotPage{}, err
		}
	} else {
		var ok bool
		if cursor, after, ok = decodePageToken(pageToken); !ok {
			return SnapshotPage{}, ErrInvalidCursor
		}
	}
	nodes, err := listSubtree(ctx, s.db, userID, start, after, limit+1)
	if err != nil {
		return SnapshotPage{}, err
	}
	page := SnapshotPage{Nodes: nodes, Cursor: cursor}
	if len(nodes) > limit {
		page.Nodes = nodes[:limit]
		page.NextPageToken = encodePageToken(cursor, nodes[limit-1].ID)
	}
	return page, nil
}

func encodePageToken(cursor int64, afterID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(cursor, 10) + ":" + afterID))
}

func decodePageToken(tok string) (int64, string, bool) {
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return 0, "", false
	}
	c, after, ok := strings.Cut(string(b), ":")
	if !ok {
		return 0, "", false
	}
	cursor, err := strconv.ParseInt(c, 10, 64)
	return cursor, after, err == nil && cursor >= 0
}

// Change is the current state of a node that changed after a cursor.
type Change struct {
	ID string
	// Deleted is true if the node is in the trash, under a trashed folder,
	// or permanently deleted. Clients remove it (and, for a folder, its
	// contents) locally.
	Deleted bool
	// Node is the current state; nil if permanently deleted.
	Node *Node
}

type ChangesPage struct {
	Changes []Change
	Cursor  int64 // pass to the next Changes call
	HasMore bool
}

// Changes returns every node changed after cursor, once each, in its current
// state. This is state-based: clients don't replay operations, they apply the
// latest state by node id.
//
// When a folder appears in a client's scope (created, moved in, restored), the
// client lists its contents with Snapshot: its descendants did not change and
// so are not in the feed.
func (s *Service) Changes(ctx context.Context, userID string, cursor int64, limit int) (ChangesPage, error) {
	if cursor < 0 {
		return ChangesPage{}, ErrInvalidCursor
	}
	limit = clampLimit(limit)
	rows, err := s.q.ChangedNodesSince(ctx, store.ChangedNodesSinceParams{UserID: userID, Seq: cursor, Limit: int64(limit + 1)})
	if err != nil {
		return ChangesPage{}, err
	}
	page := ChangesPage{Cursor: cursor}
	if len(rows) > limit {
		rows, page.HasMore = rows[:limit], true
	}
	for _, r := range rows {
		page.Cursor = r.Seq
		n, err := s.q.GetNode(ctx, store.GetNodeParams{ID: r.NodeID, UserID: userID})
		if errors.Is(err, sql.ErrNoRows) {
			page.Changes = append(page.Changes, Change{ID: r.NodeID, Deleted: true})
			continue
		}
		if err != nil {
			return ChangesPage{}, err
		}
		p, live, err := nodePath(ctx, s.db, userID, n.ID)
		if errors.Is(err, sql.ErrNoRows) { // purged between the two queries
			page.Changes = append(page.Changes, Change{ID: r.NodeID, Deleted: true})
			continue
		}
		if err != nil {
			return ChangesPage{}, err
		}
		page.Changes = append(page.Changes, Change{ID: n.ID, Deleted: !live, Node: &Node{Node: n, Path: p}})
	}
	return page, nil
}
