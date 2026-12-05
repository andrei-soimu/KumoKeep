-- Background jobs (internal/jobs) and the Photos app (internal/photos): an
-- index over images and videos under each user's /Photos folder, and
-- albums. The files are the truth; thumbnails live in cache/thumbnails/.
-- See docs/ARCHITECTURE.md#photos and #background-jobs.

-- +goose Up
CREATE TABLE jobs (
    id           INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
    kind         TEXT    NOT NULL,
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    key          TEXT    NOT NULL,                -- what it is about, e.g. a node id
    run_at       INTEGER NOT NULL,                -- Unix ms; when it may run next
    locked_until INTEGER,                         -- Unix ms; a worker has it until then
    attempts     INTEGER NOT NULL DEFAULT 0,
    gen          INTEGER NOT NULL DEFAULT 0,      -- +1 when enqueued again
    last_error   TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL
) STRICT;

-- One pending job per thing: enqueueing again just makes it due now.
CREATE UNIQUE INDEX jobs_kind_key ON jobs (kind, key);
CREATE INDEX jobs_due ON jobs (run_at);

CREATE TABLE photos (
    node_id      TEXT    NOT NULL PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
    user_id      TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path         TEXT    NOT NULL,                -- relative to /Photos: "2026/12/IMG_0001.jpg"
    kind         TEXT    NOT NULL CHECK (kind IN ('image', 'video')),
    mime         TEXT    NOT NULL,
    size         INTEGER NOT NULL,
    version      INTEGER NOT NULL,                -- the node version indexed
    taken_ms     INTEGER NOT NULL,                -- when it was taken, Unix ms; see taken_local
    -- 1: taken_ms is a camera's wall-clock time (EXIF) stored as if UTC, zone
    -- unknown; 0: a real instant (a video's creation time, the file time).
    taken_local  INTEGER NOT NULL DEFAULT 0,
    width        INTEGER NOT NULL DEFAULT 0,      -- as displayed (rotation applied)
    height       INTEGER NOT NULL DEFAULT 0,
    duration_ms  INTEGER NOT NULL DEFAULT 0,      -- videos
    camera       TEXT    NOT NULL DEFAULT '',
    latitude     REAL,
    longitude    REAL,
    -- Processing: 'pending' until metadata and thumbnails are made for this
    -- version, then 'ready', or 'failed' (shown without a thumbnail).
    state        TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'ready', 'failed')),
    thumb_format TEXT    NOT NULL DEFAULT '',     -- 'webp' or 'jpeg'
    thumb_version INTEGER NOT NULL DEFAULT 0      -- the version the thumbnails show
) STRICT;

CREATE INDEX photos_timeline ON photos (user_id, taken_ms DESC, node_id DESC);

-- The change journal position each user's photo index reflects.
CREATE TABLE photos_index (
    user_id TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    cursor  INTEGER NOT NULL,
    format  INTEGER NOT NULL
) STRICT;

CREATE TABLE albums (
    id            TEXT    NOT NULL PRIMARY KEY,   -- UUID
    user_id       TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          TEXT    NOT NULL,
    cover_node_id TEXT    REFERENCES nodes (id) ON DELETE SET NULL,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX albums_user ON albums (user_id);

-- Albums point at files, so a photo can be in many albums without copies,
-- and stays in them when it is renamed or moved.
CREATE TABLE album_items (
    album_id TEXT    NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    node_id  TEXT    NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    added_at INTEGER NOT NULL,
    PRIMARY KEY (album_id, node_id)
) STRICT;

CREATE INDEX album_items_node ON album_items (node_id);

-- +goose Down
DROP TABLE album_items;
DROP TABLE albums;
DROP TABLE photos_index;
DROP TABLE photos;
DROP TABLE jobs;
