package files

import (
	"context"
	"database/sql"
	"strings"

	"github.com/andrei-soimu/KumoKeep/server/internal/db/store"
)

// Recursive queries that sqlc can't generate. All are scoped by user_id.

const nodeColumns = `nodes.id, nodes.user_id, nodes.parent_id, nodes.name, nodes.kind, nodes.size,
	nodes.sha256, nodes.mime, nodes.mtime_ms, nodes.version, nodes.created_at, nodes.updated_at, nodes.trashed_at`

func scanNode(row interface{ Scan(...any) error }, extra ...any) (store.Node, error) {
	var n store.Node
	dest := append([]any{&n.ID, &n.UserID, &n.ParentID, &n.Name, &n.Kind, &n.Size,
		&n.Sha256, &n.Mime, &n.MtimeMs, &n.Version, &n.CreatedAt, &n.UpdatedAt, &n.TrashedAt}, extra...)
	return n, row.Scan(dest...)
}

// nodePath returns a node's path from the user's root ("/" for the root) and
// whether it is live: neither it nor any ancestor is in the trash.
func nodePath(ctx context.Context, db store.DBTX, userID, id string) (string, bool, error) {
	rows, err := db.QueryContext(ctx, `
		WITH RECURSIVE anc(id, parent_id, name, trashed, depth) AS (
			SELECT id, parent_id, name, trashed_at IS NOT NULL, 0 FROM nodes WHERE id = ? AND user_id = ?
			UNION ALL
			SELECT n.id, n.parent_id, n.name, n.trashed_at IS NOT NULL, anc.depth + 1
			FROM nodes n JOIN anc ON n.id = anc.parent_id
			WHERE n.user_id = ? AND anc.depth < 1000
		)
		SELECT name, trashed FROM anc ORDER BY depth DESC`, id, userID, userID)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var parts []string
	live, found := true, false
	for rows.Next() {
		var name string
		var trashed bool
		if err := rows.Scan(&name, &trashed); err != nil {
			return "", false, err
		}
		found = true
		if trashed {
			live = false
		}
		if name != "" {
			parts = append(parts, name)
		}
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	if !found {
		return "", false, sql.ErrNoRows
	}
	return "/" + strings.Join(parts, "/"), live, nil
}

// listSubtree returns live nodes in the subtree of start (including start
// itself), ordered by id, with ids greater than afterID, at most limit.
func listSubtree(ctx context.Context, db store.DBTX, userID string, start Node, afterID string, limit int) ([]Node, error) {
	rows, err := db.QueryContext(ctx, `
		WITH RECURSIVE sub(id, path) AS (
			SELECT ?, ?
			UNION ALL
			SELECT n.id, CASE WHEN sub.path = '/' THEN '/' || n.name ELSE sub.path || '/' || n.name END
			FROM nodes n JOIN sub ON n.parent_id = sub.id
			WHERE n.user_id = ? AND n.trashed_at IS NULL
		)
		SELECT `+nodeColumns+`, sub.path FROM sub JOIN nodes ON nodes.id = sub.id
		WHERE nodes.user_id = ? AND nodes.id > ?
		ORDER BY nodes.id
		LIMIT ?`, start.ID, start.Path, userID, userID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var p string
		n, err := scanNode(rows, &p)
		if err != nil {
			return nil, err
		}
		out = append(out, Node{Node: n, Path: p})
	}
	return out, rows.Err()
}

// detachTrashed moves items that were trashed on their own from inside id's
// subtree to the root, so deleting id (which cascades to its subtree) doesn't
// take their index rows with it while their data is still in .trash. They
// stay in the trash and restore to the root.
func detachTrashed(ctx context.Context, db store.DBTX, userID, id, rootID string) error {
	_, err := db.ExecContext(ctx, `
		WITH RECURSIVE sub(id, trashed) AS (
			SELECT id, 0 FROM nodes WHERE id = ? AND user_id = ?
			UNION ALL
			SELECT n.id, n.trashed_at IS NOT NULL
			FROM nodes n JOIN sub ON n.parent_id = sub.id
			WHERE n.user_id = ? AND sub.trashed = 0
		)
		UPDATE nodes SET parent_id = ? WHERE user_id = ? AND id IN (SELECT id FROM sub WHERE trashed)`,
		id, userID, userID, rootID, userID)
	return err
}

// Subtree returns every live node under start (start included), with paths.
func (s *Service) Subtree(ctx context.Context, userID string, start Node) ([]Node, error) {
	var out []Node
	after := ""
	for {
		page, err := listSubtree(ctx, s.db, userID, start, after, 1000)
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < 1000 {
			return out, nil
		}
		after = page[len(page)-1].ID
	}
}
