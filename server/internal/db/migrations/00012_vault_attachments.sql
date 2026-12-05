-- Vault attachments: files the apps encrypt before upload, kept under
-- <data>/vault/attachments/<cipher id>/<attachment id>. They count toward the
-- user's storage quota. See docs/ARCHITECTURE.md#password-manager.

-- +goose Up
CREATE TABLE vault_attachments (
    id         TEXT    NOT NULL PRIMARY KEY,   -- random, 20 hex characters
    cipher_id  TEXT    NOT NULL REFERENCES vault_ciphers (id) ON DELETE CASCADE,
    user_id    TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    file_name  TEXT    NOT NULL,               -- encrypted
    key        TEXT,                           -- the file's key, encrypted
    size       INTEGER NOT NULL,               -- bytes (encrypted)
    uploaded   INTEGER NOT NULL DEFAULT 0,     -- the file is on disk
    created_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX vault_attachments_cipher ON vault_attachments (cipher_id);
CREATE INDEX vault_attachments_user ON vault_attachments (user_id);

-- +goose Down
DROP TABLE vault_attachments;
