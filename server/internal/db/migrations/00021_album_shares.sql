-- Share links to albums: a link points to a file or folder (node_id) or to
-- an album (album_id), never both. An album link shows the album as it is
-- (photos added later appear) and is deleted with the album. SQLite can't
-- drop NOT NULL from a column, so the table is rebuilt.

-- +goose Up
CREATE TABLE shares_new (
    id               TEXT    NOT NULL PRIMARY KEY,
    user_id          TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id          TEXT    REFERENCES nodes (id) ON DELETE CASCADE,
    album_id         TEXT    REFERENCES albums (id) ON DELETE CASCADE,
    token            TEXT    NOT NULL UNIQUE,
    password_hash    TEXT,
    expires_at       INTEGER,
    created_at       INTEGER NOT NULL,
    revoked_at       INTEGER,
    downloads        INTEGER NOT NULL DEFAULT 0,
    last_accessed_at INTEGER,
    CHECK ((node_id IS NULL) <> (album_id IS NULL))
) STRICT;

INSERT INTO shares_new (id, user_id, node_id, token, password_hash, expires_at, created_at, revoked_at, downloads, last_accessed_at)
SELECT id, user_id, node_id, token, password_hash, expires_at, created_at, revoked_at, downloads, last_accessed_at FROM shares;
DROP TABLE shares;
ALTER TABLE shares_new RENAME TO shares;

CREATE INDEX shares_user ON shares (user_id);
CREATE INDEX shares_node ON shares (node_id);
CREATE INDEX shares_album ON shares (album_id);

-- +goose Down
DELETE FROM shares WHERE album_id IS NOT NULL;
CREATE TABLE shares_old (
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
INSERT INTO shares_old SELECT id, user_id, node_id, token, password_hash, expires_at, created_at, revoked_at, downloads, last_accessed_at FROM shares;
DROP TABLE shares;
ALTER TABLE shares_old RENAME TO shares;
CREATE INDEX shares_user ON shares (user_id);
CREATE INDEX shares_node ON shares (node_id);
