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
SELECT CAST(COALESCE(SUM(size), 0) AS INTEGER) FROM nodes WHERE user_id = ?;

-- name: InsertChange :one
INSERT INTO changes (user_id, node_id, op, created_at) VALUES (?, ?, ?, ?)
RETURNING seq;

-- name: CurrentCursor :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) FROM changes WHERE user_id = ?;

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
