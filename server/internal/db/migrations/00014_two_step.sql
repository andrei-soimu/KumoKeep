-- Two-step sign-in for KumoKeep accounts: authenticator codes (TOTP),
-- passkeys (WebAuthn) and one-time recovery codes. See
-- docs/ARCHITECTURE.md#two-step-sign-in.

-- +goose Up
CREATE TABLE user_totp (
    user_id    TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret     BLOB    NOT NULL,             -- 20 random bytes
    last_step  INTEGER NOT NULL,             -- newest time step used: each code works once
    created_at INTEGER NOT NULL
) STRICT;

-- A secret waiting for its first code, for 10 minutes.
CREATE TABLE user_totp_setup (
    user_id    TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    secret     BLOB    NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE passkeys (
    id            TEXT    NOT NULL PRIMARY KEY,
    user_id       TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    credential_id BLOB    NOT NULL UNIQUE,
    name          TEXT    NOT NULL,
    credential    TEXT    NOT NULL,          -- the WebAuthn credential record, JSON
    created_at    INTEGER NOT NULL,
    last_used_at  INTEGER
) STRICT;

CREATE INDEX passkeys_user_id ON passkeys (user_id);

-- Ten codes, each signs in once. Only their SHA-256 is kept.
CREATE TABLE recovery_codes (
    user_id   TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    code_hash BLOB    NOT NULL,
    used_at   INTEGER,
    PRIMARY KEY (user_id, code_hash)
) STRICT;

-- Sign-ins half done (the password checked, the second step to come) and
-- passkey ceremonies in progress. user_id is NULL for a passkey sign-in
-- that hasn't said whose passkey it is yet.
CREATE TABLE login_challenges (
    token_hash BLOB    NOT NULL PRIMARY KEY,
    user_id    TEXT REFERENCES users (id) ON DELETE CASCADE,
    purpose    TEXT    NOT NULL CHECK (purpose IN ('second_step', 'passkey_login', 'passkey_register')),
    webauthn   TEXT,                         -- the ceremony's session data, JSON
    attempts   INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL
) STRICT;

CREATE INDEX login_challenges_expires_at ON login_challenges (expires_at);

-- +goose Down
DROP TABLE login_challenges;
DROP TABLE recovery_codes;
DROP TABLE passkeys;
DROP TABLE user_totp_setup;
DROP TABLE user_totp;
