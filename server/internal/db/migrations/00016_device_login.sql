-- Apps sign in with a password (docs/ARCHITECTURE.md#app-sign-in): a pending
-- second step for an app keeps the device it will create. SQLite can't
-- change a CHECK, so the table is rebuilt; pending sign-ins last 5 minutes
-- and aren't kept.

-- +goose Up
DROP TABLE login_challenges;

CREATE TABLE login_challenges (
    token_hash BLOB    NOT NULL PRIMARY KEY,
    user_id    TEXT REFERENCES users (id) ON DELETE CASCADE,
    purpose    TEXT    NOT NULL CHECK (purpose IN ('second_step', 'device_second_step', 'passkey_login', 'passkey_register')),
    webauthn   TEXT,                         -- the ceremony's session data, JSON
    device     TEXT,                         -- device_second_step: the device to create, JSON
    attempts   INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX login_challenges_expires_at ON login_challenges (expires_at);

-- +goose Down
DROP TABLE login_challenges;

CREATE TABLE login_challenges (
    token_hash BLOB    NOT NULL PRIMARY KEY,
    user_id    TEXT REFERENCES users (id) ON DELETE CASCADE,
    purpose    TEXT    NOT NULL CHECK (purpose IN ('second_step', 'passkey_login', 'passkey_register')),
    webauthn   TEXT,
    attempts   INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX login_challenges_expires_at ON login_challenges (expires_at);
