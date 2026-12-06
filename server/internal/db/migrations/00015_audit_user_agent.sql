-- The audit log keeps the client's user agent too, for the activity lists
-- (see docs/ARCHITECTURE.md#activity-and-audit-log).

-- +goose Up
ALTER TABLE audit_log ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE audit_log DROP COLUMN user_agent;
