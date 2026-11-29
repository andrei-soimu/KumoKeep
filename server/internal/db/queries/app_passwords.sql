-- name: CreateAppPassword :one
INSERT INTO app_passwords (id, user_id, name, token_hash, created_at)
VALUES (?, ?, ?, ?, ?)
RETURNING *;

-- name: ListAppPasswords :many
SELECT * FROM app_passwords WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC;

-- name: CountAppPasswords :one
SELECT COUNT(*) FROM app_passwords WHERE user_id = ? AND revoked_at IS NULL;

-- name: RevokeAppPassword :execrows
UPDATE app_passwords SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL;

-- name: GetAppPasswordWithUser :one
SELECT sqlc.embed(app_passwords), sqlc.embed(users)
FROM app_passwords
JOIN users ON users.id = app_passwords.user_id
WHERE app_passwords.token_hash = ? AND app_passwords.revoked_at IS NULL;

-- name: TouchAppPassword :exec
UPDATE app_passwords SET last_used_at = ?, last_ip = ? WHERE id = ?;
