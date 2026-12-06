-- Albums keep their photos in the order they were added (position, from
-- 1), unless the album is set to sort by date taken. The cover, unless
-- chosen, is the first photo. See docs/ARCHITECTURE.md#photos.

-- +goose Up
ALTER TABLE album_items ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
ALTER TABLE albums ADD COLUMN sort TEXT NOT NULL DEFAULT 'added' CHECK (sort IN ('added', 'taken'));

-- Photos already in albums: by when they were added, then by date taken
-- (a rank counted with a subquery, which sqlc can parse).
UPDATE album_items SET position = (
    SELECT count(*) FROM album_items j
    WHERE j.album_id = album_items.album_id AND (
        j.added_at < album_items.added_at OR (j.added_at = album_items.added_at AND (
            (SELECT COALESCE(max(taken_ms), 0) FROM photos WHERE node_id = j.node_id) <
            (SELECT COALESCE(max(taken_ms), 0) FROM photos WHERE node_id = album_items.node_id)
            OR ((SELECT COALESCE(max(taken_ms), 0) FROM photos WHERE node_id = j.node_id) =
                (SELECT COALESCE(max(taken_ms), 0) FROM photos WHERE node_id = album_items.node_id)
                AND j.node_id <= album_items.node_id)))));

CREATE INDEX album_items_position ON album_items (album_id, position);

-- +goose Down
DROP INDEX album_items_position;
ALTER TABLE albums DROP COLUMN sort;
ALTER TABLE album_items DROP COLUMN position;
