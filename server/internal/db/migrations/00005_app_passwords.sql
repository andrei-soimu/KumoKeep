-- App passwords: per-client credentials for WebDAV (HTTP Basic). They can't
-- sign in to the web app or the API. Stored as SHA-256 hashes.

-- +goose Up
CREATE TABLE app_passwords (
    id           TEXT    NOT NULL PRIMARY KEY,
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL,
    token_hash   BLOB    NOT NULL UNIQUE,
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER,
    last_ip      TEXT    NOT NULL DEFAULT '',
    revoked_at   INTEGER
) STRICT;

CREATE INDEX app_passwords_user ON app_passwords (user_id);

-- +goose Down
DROP TABLE app_passwords;
