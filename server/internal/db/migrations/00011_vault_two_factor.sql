-- Two-step login for the password vault: authenticator codes (TOTP), set
-- up from the web app. See docs/ARCHITECTURE.md#password-manager.

-- +goose Up
CREATE TABLE vault_two_factor (
    user_id       TEXT    NOT NULL PRIMARY KEY REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    totp_secret   BLOB    NOT NULL,             -- 20 random bytes
    last_step     INTEGER NOT NULL,             -- last 30-second step used; older codes are refused
    recovery_hash BLOB    NOT NULL,             -- SHA-256 of the recovery code
    created_at    INTEGER NOT NULL
) STRICT;

-- A secret shown in the web app, until a code from it confirms the set-up.
CREATE TABLE vault_two_factor_setup (
    user_id     TEXT    NOT NULL PRIMARY KEY REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    totp_secret BLOB    NOT NULL,
    expires_at  INTEGER NOT NULL
) STRICT;

-- "Remember me" in an app: the next sign-ins from that device skip the code.
ALTER TABLE vault_devices ADD COLUMN remember_hash BLOB;      -- SHA-256 of the remember token
ALTER TABLE vault_devices ADD COLUMN remember_expires INTEGER;

-- +goose Down
ALTER TABLE vault_devices DROP COLUMN remember_expires;
ALTER TABLE vault_devices DROP COLUMN remember_hash;
DROP TABLE vault_two_factor_setup;
DROP TABLE vault_two_factor;
