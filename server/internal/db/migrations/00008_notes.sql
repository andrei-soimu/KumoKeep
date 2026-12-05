-- Notes index: Markdown files under each user's /Notes folder. The files are
-- the truth; these tables are rebuilt from them (internal/notes). See
-- docs/ARCHITECTURE.md#notes.

-- +goose Up
CREATE TABLE notes (
    node_id  TEXT    NOT NULL PRIMARY KEY REFERENCES nodes (id) ON DELETE CASCADE,
    user_id  TEXT    NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path     TEXT    NOT NULL,                  -- relative to /Notes: "Work/Ideas.md"
    notebook TEXT    NOT NULL,                  -- its folder: "Work", '' at the top
    title    TEXT    NOT NULL,
    snippet  TEXT    NOT NULL,                  -- start of the text, plain
    size     INTEGER NOT NULL,
    mtime_ms INTEGER NOT NULL,
    version  INTEGER NOT NULL                   -- the node version indexed
) STRICT;

CREATE INDEX notes_user ON notes (user_id, mtime_ms);

CREATE TABLE note_tags (
    node_id TEXT NOT NULL REFERENCES notes (node_id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    tag     TEXT NOT NULL COLLATE NOCASE,
    PRIMARY KEY (node_id, tag)
) STRICT;

CREATE INDEX note_tags_user ON note_tags (user_id, tag);

-- Folders under /Notes (notebooks), including empty ones.
CREATE TABLE note_folders (
    user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    path    TEXT NOT NULL,                      -- relative to /Notes: "Work/2026"
    PRIMARY KEY (user_id, path)
) STRICT;

-- The change journal position each user's index reflects, and the index
-- format it was built with (a new format rebuilds it).
CREATE TABLE notes_index (
    user_id TEXT    NOT NULL PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    cursor  INTEGER NOT NULL,
    format  INTEGER NOT NULL
) STRICT;

-- Full-text search. rowid = notes.rowid; diacritics folded ("citta" finds "città").
CREATE VIRTUAL TABLE notes_fts USING fts5 (title, tags, body, tokenize = 'unicode61 remove_diacritics 2');

-- Notes rows also go when their node is purged or their user deleted
-- (cascades), so their search rows must follow.
-- +goose StatementBegin
CREATE TRIGGER notes_fts_delete AFTER DELETE ON notes BEGIN
    DELETE FROM notes_fts WHERE rowid = old.rowid;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER notes_fts_delete;
DROP TABLE notes_fts;
DROP TABLE notes_index;
DROP TABLE note_folders;
DROP TABLE note_tags;
DROP TABLE notes;
