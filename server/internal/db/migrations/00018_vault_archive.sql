-- Archived vault items: each user's own, like folder and favorite. The apps
-- hide archived items from the vault list and autofill
-- (docs/ARCHITECTURE.md#password-manager).

-- +goose Up
ALTER TABLE vault_cipher_prefs ADD COLUMN archived_ms INTEGER;

-- +goose Down
ALTER TABLE vault_cipher_prefs DROP COLUMN archived_ms;
