-- Share links: read-only public links to a file or folder, optionally with a
-- password (Argon2id) and an expiry. A link follows its node through renames
-- and moves, pauses while the node is in the trash, and is deleted with it.
-- The token is stored so the owner can copy the link again; it grants read
-- access to content the database already holds.

-- +goose Up
CREATE TABLE shares (
    id               TEXT    NOT NULL PRIMARY KEY,
    user_id          TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id          TEXT    NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    token            TEXT    NOT NULL UNIQUE,
    password_hash    TEXT,
    expires_at       INTEGER,
    created_at       INTEGER NOT NULL,
    revoked_at       INTEGER,
    downloads        INTEGER NOT NULL DEFAULT 0,
    last_accessed_at INTEGER
) STRICT;

CREATE INDEX shares_user ON shares (user_id);
CREATE INDEX shares_node ON shares (node_id);

-- +goose Down
DROP TABLE shares;
