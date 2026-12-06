-- name: CreateShare :one
INSERT INTO shares (id, user_id, node_id, album_id, token, password_hash, expires_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CountShares :one
SELECT COUNT(*) FROM shares WHERE user_id = ? AND revoked_at IS NULL;

-- name: ListShares :many
SELECT * FROM shares WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC;

-- name: ListNodeShares :many
SELECT * FROM shares WHERE user_id = ? AND node_id = ? AND revoked_at IS NULL ORDER BY created_at DESC;

-- name: ListAlbumShares :many
SELECT * FROM shares WHERE user_id = ? AND album_id = ? AND revoked_at IS NULL ORDER BY created_at DESC;

-- name: GetShareByToken :one
SELECT * FROM shares WHERE token = ? AND revoked_at IS NULL;

-- name: RevokeShare :execrows
UPDATE shares SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL;

-- name: TouchShare :exec
UPDATE shares SET last_accessed_at = ? WHERE id = ?;

-- name: CountShareDownload :exec
UPDATE shares SET downloads = downloads + 1, last_accessed_at = ? WHERE id = ?;
