-- Devices: desktop and mobile clients approved from the browser
-- (OAuth for native apps, RFC 8252: loopback redirect + PKCE).
-- See docs/ARCHITECTURE.md#desktop-login. Tokens and codes are stored as SHA-256 hashes.

-- +goose Up
CREATE TABLE devices (
    id           TEXT    NOT NULL PRIMARY KEY,
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         TEXT    NOT NULL,                    -- e.g. the computer's hostname
    kind         TEXT    NOT NULL CHECK (kind IN ('desktop', 'mobile', 'cli')),
    scopes       TEXT    NOT NULL,                    -- space-separated, e.g. "files vault.backup"
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    last_ip      TEXT    NOT NULL,
    revoked_at   INTEGER
) STRICT;

CREATE INDEX devices_user ON devices (user_id);

CREATE TABLE device_tokens (
    token_hash BLOB    NOT NULL PRIMARY KEY,
    device_id  TEXT    NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('access', 'refresh')),
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at    INTEGER                                 -- refresh tokens: set when exchanged
) STRICT;

CREATE INDEX device_tokens_device ON device_tokens (device_id);
CREATE INDEX device_tokens_expires ON device_tokens (expires_at);

-- One-time authorization codes, valid for two minutes.
CREATE TABLE device_auth_codes (
    code_hash      BLOB    NOT NULL PRIMARY KEY,
    user_id        TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    device_name    TEXT    NOT NULL,
    device_kind    TEXT    NOT NULL,
    scopes         TEXT    NOT NULL,
    redirect_uri   TEXT    NOT NULL,
    code_challenge TEXT    NOT NULL,                  -- PKCE S256
    created_at     INTEGER NOT NULL,
    expires_at     INTEGER NOT NULL,
    used_at        INTEGER
) STRICT;

-- +goose Down
DROP TABLE device_auth_codes;
DROP TABLE device_tokens;
DROP TABLE devices;
