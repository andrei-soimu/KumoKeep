-- Files: node index, change journal and resumable uploads.
-- See docs/ARCHITECTURE.md#sync-api. Content lives on disk under
-- users/<user-id>/files/<path>; these tables index it.

-- +goose Up
CREATE TABLE nodes (
    id         TEXT    NOT NULL PRIMARY KEY,            -- UUID, stable across renames and moves
    user_id    TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    parent_id  TEXT REFERENCES nodes (id) ON DELETE CASCADE, -- NULL only for the user's root
    name       TEXT    NOT NULL,                        -- NFC-normalised; '' for the root
    kind       TEXT    NOT NULL CHECK (kind IN ('file', 'dir')),
    size       INTEGER NOT NULL,                        -- bytes; 0 for folders
    sha256     BLOB,                                    -- files only
    mime       TEXT    NOT NULL,
    mtime_ms   INTEGER NOT NULL,                        -- content modification time, Unix ms
    version    INTEGER NOT NULL,                        -- +1 on every change to this node
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    trashed_at INTEGER                                  -- set when this node was moved to the trash
) STRICT;

CREATE UNIQUE INDEX nodes_root ON nodes (user_id) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX nodes_live_name ON nodes (parent_id, name) WHERE trashed_at IS NULL;
CREATE INDEX nodes_user ON nodes (user_id);
CREATE INDEX nodes_trashed ON nodes (user_id, trashed_at) WHERE trashed_at IS NOT NULL;

-- Append-only journal. Clients ask for changes after a cursor (seq) and get
-- the current state of every node changed since then.
CREATE TABLE changes (
    seq        INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
    user_id    TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id    TEXT    NOT NULL,                        -- no FK: entries outlive purged nodes
    op         TEXT    NOT NULL CHECK (op IN ('create', 'update', 'move', 'delete', 'restore', 'purge')),
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX changes_user_seq ON changes (user_id, seq);

-- tus uploads in progress. Bytes go to users/<user-id>/.uploads/<id>.
CREATE TABLE uploads (
    id           TEXT    NOT NULL PRIMARY KEY,
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    parent_id    TEXT    NOT NULL,
    name         TEXT    NOT NULL,
    length       INTEGER NOT NULL,
    received     INTEGER NOT NULL,
    base_version INTEGER NOT NULL,                      -- 0 = must not exist yet
    sha256       BLOB,                                  -- expected hash, if the client sent one
    mtime_ms     INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL
) STRICT;

CREATE INDEX uploads_expires ON uploads (expires_at);

-- +goose Down
DROP TABLE uploads;
DROP TABLE changes;
DROP TABLE nodes;
