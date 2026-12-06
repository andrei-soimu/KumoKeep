-- Links between notes, as keys (internal/notes/links.go): "name:plan" or
-- "path:work/plan". Resolved when read, so a link to a note that doesn't
-- exist yet starts working when it's made. See docs/ARCHITECTURE.md#notes.

-- +goose Up
CREATE TABLE note_links (
    node_id TEXT NOT NULL REFERENCES notes (node_id) ON DELETE CASCADE,
    user_id TEXT NOT NULL,
    target  TEXT NOT NULL,
    PRIMARY KEY (node_id, target)
) STRICT;

CREATE INDEX note_links_target ON note_links (user_id, target);

-- +goose Down
DROP TABLE note_links;
