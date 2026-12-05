-- Password vault (internal/vault): a server for the Bitwarden client
-- protocol. Everything secret arrives encrypted by the client; the server
-- stores ciphertext it can't read. See docs/ARCHITECTURE.md#password-manager.

-- +goose Up
CREATE TABLE vault_accounts (
    user_id         TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    email           TEXT    NOT NULL UNIQUE COLLATE NOCASE, -- the vault login, and the KDF salt (lowercased)
    name            TEXT    NOT NULL,
    password_hash   TEXT    NOT NULL,           -- Argon2id of the client's master password hash
    password_hint   TEXT    NOT NULL DEFAULT '',
    kdf             INTEGER NOT NULL,           -- 0 PBKDF2-SHA256, 1 Argon2id
    kdf_iterations  INTEGER NOT NULL,
    kdf_memory      INTEGER,                    -- Argon2id only (MiB)
    kdf_parallelism INTEGER,
    user_key        TEXT    NOT NULL,           -- the user key, wrapped by the master key
    key_id          TEXT,                       -- the apps' id for the user key (32 hex)
    public_key      TEXT    NOT NULL,           -- RSA public key (base64 DER)
    private_key     TEXT    NOT NULL,           -- RSA private key, wrapped by the user key
    security_stamp  TEXT    NOT NULL,           -- changes log every device out
    revision_ms     INTEGER NOT NULL,           -- last change to anything in the vault
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

-- A KumoKeep user may create their vault account until expires_at
-- (opened from the web app).
CREATE TABLE vault_registrations (
    user_id    TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
) STRICT;

-- Apps signed in to a vault.
CREATE TABLE vault_devices (
    id           TEXT    NOT NULL PRIMARY KEY,  -- UUID
    user_id      TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    identifier   TEXT    NOT NULL,              -- the app's own device id
    type         INTEGER NOT NULL,              -- the client's device type number
    name         TEXT    NOT NULL,
    refresh_hash BLOB    UNIQUE,                -- SHA-256 of the refresh token
    expires_at   INTEGER NOT NULL,              -- refresh token expiry (sliding)
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    UNIQUE (user_id, identifier)
) STRICT;

CREATE TABLE vault_folders (
    id          TEXT    NOT NULL PRIMARY KEY,
    user_id     TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    name        TEXT    NOT NULL,               -- encrypted
    created_ms  INTEGER NOT NULL,
    revision_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX vault_folders_user ON vault_folders (user_id);

CREATE TABLE vault_ciphers (
    id          TEXT    NOT NULL PRIMARY KEY,
    user_id     TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    folder_id   TEXT    REFERENCES vault_folders (id) ON DELETE SET NULL,
    type        INTEGER NOT NULL,               -- 1 login, 2 note, 3 card, 4 identity, 5 SSH key…
    data        TEXT    NOT NULL,               -- the client's encrypted fields, as JSON
    favorite    INTEGER NOT NULL DEFAULT 0,
    created_ms  INTEGER NOT NULL,
    revision_ms INTEGER NOT NULL,
    deleted_ms  INTEGER                         -- in the vault's trash since
) STRICT;

CREATE INDEX vault_ciphers_user ON vault_ciphers (user_id);

-- Server secrets, created on first start: the access token signing key.
CREATE TABLE vault_secrets (
    name  TEXT NOT NULL PRIMARY KEY,
    value BLOB NOT NULL
) STRICT;

-- +goose Down
DROP TABLE vault_secrets;
DROP TABLE vault_ciphers;
DROP TABLE vault_folders;
DROP TABLE vault_devices;
DROP TABLE vault_registrations;
DROP TABLE vault_accounts;
