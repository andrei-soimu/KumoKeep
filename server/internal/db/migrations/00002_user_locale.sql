-- Per-user language preference. Validated in Go (internal/locale) rather than
-- with a CHECK constraint, so adding a language needs no table rebuild.

-- +goose Up
ALTER TABLE users ADD COLUMN locale TEXT NOT NULL DEFAULT 'en';

-- +goose Down
ALTER TABLE users DROP COLUMN locale;
