-- Journal pruning and rescans. See docs/ARCHITECTURE.md#sync-api.

-- +goose Up
-- Highest seq removed from a user's journal by pruning. Cursors below it
-- may have missed a deletion, so the server answers 410 cursor_expired and
-- the client starts again from a snapshot.
ALTER TABLE users ADD COLUMN journal_floor INTEGER NOT NULL DEFAULT 0;

-- Compaction keeps only each node's latest entry.
CREATE INDEX changes_user_node ON changes (user_id, node_id, seq);
CREATE INDEX changes_purged ON changes (created_at) WHERE op = 'purge';

-- +goose Down
DROP INDEX changes_purged;
DROP INDEX changes_user_node;
ALTER TABLE users DROP COLUMN journal_floor;
