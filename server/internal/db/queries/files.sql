-- Every query is scoped by user_id: a node id from another user is "not found".
-- Recursive path queries live in internal/files/paths.go.

-- name: GetRoot :one
SELECT * FROM nodes WHERE user_id = ? AND parent_id IS NULL;

-- name: GetNode :one
SELECT * FROM nodes WHERE id = ? AND user_id = ?;

-- name: GetLiveChild :one
SELECT * FROM nodes
WHERE user_id = ? AND parent_id = ? AND name = ? AND trashed_at IS NULL;

-- name: ListLiveChildren :many
SELECT * FROM nodes
WHERE user_id = ? AND parent_id = ? AND trashed_at IS NULL
ORDER BY kind = 'file', name; -- folders first

-- name: InsertNode :one
INSERT INTO nodes (id, user_id, parent_id, name, kind, size, sha256, mime, mtime_ms, version, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: UpdateNodeContent :one
UPDATE nodes SET size = ?, sha256 = ?, mime = ?, mtime_ms = ?, version = version + 1, updated_at = ?
WHERE id = ? AND user_id = ?
RETURNING *;

-- name: MoveNode :one
UPDATE nodes SET parent_id = ?, name = ?, version = version + 1, updated_at = ?
WHERE id = ? AND user_id = ?
RETURNING *;

-- name: TrashNode :one
UPDATE nodes SET trashed_at = ?, version = version + 1, updated_at = ?
WHERE id = ? AND user_id = ?
RETURNING *;

-- name: RestoreNode :one
UPDATE nodes SET trashed_at = NULL, parent_id = ?, name = ?, version = version + 1, updated_at = ?
WHERE id = ? AND user_id = ?
RETURNING *;

-- name: DeleteNode :exec
DELETE FROM nodes WHERE id = ? AND user_id = ?;

-- name: ListTrash :many
SELECT * FROM nodes WHERE user_id = ? AND trashed_at IS NOT NULL ORDER BY trashed_at DESC;

-- name: ListTrashedBefore :many
SELECT * FROM nodes WHERE trashed_at IS NOT NULL AND trashed_at < ?;

-- name: UsageBytes :one
-- Files (with the trash) and password vault attachments.
SELECT CAST(COALESCE((SELECT SUM(size) FROM nodes WHERE nodes.user_id = sqlc.arg(user_id)), 0)
    + COALESCE((SELECT SUM(size) FROM vault_attachments a WHERE a.user_id = sqlc.arg(user_id)), 0) AS INTEGER);

-- name: InsertChange :one
INSERT INTO changes (user_id, node_id, op, created_at) VALUES (?, ?, ?, ?)
RETURNING seq;

-- name: CurrentCursor :one
-- Never below the journal floor: pruning may remove a user's newest entries.
SELECT CAST(MAX(
    COALESCE((SELECT MAX(seq) FROM changes WHERE changes.user_id = sqlc.arg(user_id)), 0),
    COALESCE((SELECT journal_floor FROM users WHERE users.id = sqlc.arg(user_id)), 0)
) AS INTEGER);

-- name: JournalFloor :one
SELECT journal_floor FROM users WHERE id = ?;

-- name: CompactChanges :execrows
-- Drops entries superseded by a later entry for the same node. The feed only
-- uses each node's latest entry, so no cursor sees a difference.
DELETE FROM changes WHERE seq IN (
    SELECT c.seq FROM changes c
    WHERE EXISTS (
        SELECT 1 FROM changes later
        WHERE later.user_id = c.user_id AND later.node_id = c.node_id AND later.seq > c.seq
    )
    LIMIT ?
);

-- name: ListOldPurges :many
SELECT user_id, CAST(MAX(seq) AS INTEGER) AS seq FROM changes
WHERE op = 'purge' AND created_at < ?
GROUP BY user_id;

-- name: DeleteOldPurges :execrows
DELETE FROM changes WHERE user_id = ? AND op = 'purge' AND seq <= ?;

-- name: RaiseJournalFloor :exec
UPDATE users SET journal_floor = MAX(journal_floor, CAST(sqlc.arg(seq) AS INTEGER)) WHERE id = sqlc.arg(user_id);

-- name: ListUserIDs :many
SELECT id FROM users ORDER BY created_at;

-- name: SetNodeMtime :exec
-- Rescans: the content is unchanged (same hash), only the timestamp moved.
UPDATE nodes SET mtime_ms = ? WHERE id = ? AND user_id = ?;

-- name: ChangedNodesSince :many
SELECT node_id, CAST(MAX(seq) AS INTEGER) AS seq FROM changes
WHERE user_id = ? AND seq > ?
GROUP BY node_id
ORDER BY 2
LIMIT ?;

-- name: CreateUpload :exec
INSERT INTO uploads (id, user_id, parent_id, name, length, received, base_version, sha256, mtime_ms, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?);

-- name: GetUpload :one
SELECT * FROM uploads WHERE id = ? AND user_id = ? AND expires_at > ?;

-- name: SetUploadReceived :exec
UPDATE uploads SET received = ? WHERE id = ? AND user_id = ?;

-- name: DeleteUpload :exec
DELETE FROM uploads WHERE id = ? AND user_id = ?;

-- name: ListExpiredUploads :many
SELECT * FROM uploads WHERE expires_at <= ?;

-- name: GetUserQuota :one
SELECT quota_bytes FROM users WHERE id = ?;
