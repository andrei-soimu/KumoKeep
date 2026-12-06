-- Albums keep their photos in the order they were added (position, from
-- 1), unless the album is set to sort by date taken. The cover, unless
-- chosen, is the first photo. See docs/ARCHITECTURE.md#photos.

-- +goose Up
ALTER TABLE album_items ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
ALTER TABLE albums ADD COLUMN sort TEXT NOT NULL DEFAULT 'added' CHECK (sort IN ('added', 'taken'));

-- Photos already in albums: by when they were added, then by date taken.
UPDATE album_items SET position = r.n
FROM (SELECT i.album_id, i.node_id,
             row_number() OVER (PARTITION BY i.album_id ORDER BY i.added_at, COALESCE(p.taken_ms, 0), i.node_id) AS n
      FROM album_items i LEFT JOIN photos p ON p.node_id = i.node_id) r
WHERE album_items.album_id = r.album_id AND album_items.node_id = r.node_id;

CREATE INDEX album_items_position ON album_items (album_id, position);

-- +goose Down
DROP INDEX album_items_position;
ALTER TABLE albums DROP COLUMN sort;
ALTER TABLE album_items DROP COLUMN position;
