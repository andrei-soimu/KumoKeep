-- Finds files by content, for the mobile app's photo backup: it asks which
-- of its photos the server already has (docs/ARCHITECTURE.md#photo-backup).

-- +goose Up
CREATE INDEX nodes_user_sha256 ON nodes (user_id, sha256) WHERE sha256 IS NOT NULL;

-- +goose Down
DROP INDEX nodes_user_sha256;
