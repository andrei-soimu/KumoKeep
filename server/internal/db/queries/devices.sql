-- name: CreateAuthCode :exec
INSERT INTO device_auth_codes (code_hash, user_id, device_name, device_kind, scopes, redirect_uri, code_challenge, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UseAuthCode :one
UPDATE device_auth_codes SET used_at = sqlc.arg(now)
WHERE code_hash = sqlc.arg(code_hash) AND used_at IS NULL AND expires_at > sqlc.arg(now)
RETURNING *;

-- name: DeleteExpiredAuthCodes :execrows
DELETE FROM device_auth_codes WHERE expires_at <= ?;

-- name: CreateDevice :one
INSERT INTO devices (id, user_id, name, kind, scopes, created_at, last_seen_at, last_ip)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: ListDevices :many
SELECT * FROM devices WHERE user_id = ? AND revoked_at IS NULL ORDER BY last_seen_at DESC;

-- name: RevokeDevice :execrows
UPDATE devices SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL;

-- name: DeleteDeviceTokens :exec
DELETE FROM device_tokens WHERE device_id = ?;

-- name: TouchDevice :exec
UPDATE devices SET last_seen_at = ?, last_ip = ? WHERE id = ?;

-- name: CreateDeviceToken :exec
INSERT INTO device_tokens (token_hash, device_id, kind, created_at, expires_at)
VALUES (?, ?, ?, ?, ?);

-- name: GetAccessToken :one
SELECT sqlc.embed(devices), sqlc.embed(users)
FROM device_tokens
JOIN devices ON devices.id = device_tokens.device_id
JOIN users ON users.id = devices.user_id
WHERE device_tokens.token_hash = ? AND device_tokens.kind = 'access'
  AND device_tokens.expires_at > ? AND devices.revoked_at IS NULL;

-- name: GetRefreshToken :one
SELECT device_tokens.used_at, device_tokens.expires_at, sqlc.embed(devices)
FROM device_tokens
JOIN devices ON devices.id = device_tokens.device_id
WHERE device_tokens.token_hash = ? AND device_tokens.kind = 'refresh';

-- name: MarkRefreshTokenUsed :execrows
UPDATE device_tokens SET used_at = ? WHERE token_hash = ? AND used_at IS NULL;

-- name: DeleteExpiredDeviceTokens :execrows
DELETE FROM device_tokens WHERE expires_at <= ?;
