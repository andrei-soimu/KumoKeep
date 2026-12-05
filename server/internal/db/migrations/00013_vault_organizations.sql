-- Shared vaults ("organizations" in the apps): items owned by an
-- organization instead of a user, shown to its members through
-- collections. Keys are made and wrapped in the browser and the apps; the
-- server stores them as it gets them. See docs/ARCHITECTURE.md#password-manager.
--
-- Items move to a rebuilt vault_ciphers whose owner is a user or an
-- organization, and folder and favorite (each member's own) move to
-- vault_cipher_prefs. Tables that point at vault_ciphers are rebuilt too,
-- so dropping the old one cascades into nothing.

-- +goose Up
CREATE TABLE vault_orgs (
    id          TEXT    NOT NULL PRIMARY KEY,
    name        TEXT    NOT NULL,               -- plain text, as in the apps
    public_key  TEXT    NOT NULL,               -- RSA public key (base64 DER)
    private_key TEXT    NOT NULL,               -- RSA private key, wrapped by the organization key
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE vault_org_members (
    id         TEXT    NOT NULL PRIMARY KEY,    -- the apps' "organizationUserId"
    org_id     TEXT    NOT NULL REFERENCES vault_orgs (id) ON DELETE CASCADE,
    user_id    TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    role       INTEGER NOT NULL CHECK (role IN (0, 1, 2)),   -- owner, admin, user
    status     INTEGER NOT NULL CHECK (status IN (0, 2)),    -- invited, confirmed (accepted)
    key        TEXT    NOT NULL,                -- the organization key, encrypted with the member's public key
    created_at INTEGER NOT NULL,
    UNIQUE (org_id, user_id)
) STRICT;

CREATE INDEX vault_org_members_user ON vault_org_members (user_id);

CREATE TABLE vault_collections (
    id          TEXT    NOT NULL PRIMARY KEY,
    org_id      TEXT    NOT NULL REFERENCES vault_orgs (id) ON DELETE CASCADE,
    name        TEXT    NOT NULL,               -- encrypted with the organization key
    created_ms  INTEGER NOT NULL,
    revision_ms INTEGER NOT NULL
) STRICT;

CREATE INDEX vault_collections_org ON vault_collections (org_id);

-- Which collections a member with the user role sees (owners and admins
-- see them all).
CREATE TABLE vault_collection_members (
    collection_id  TEXT    NOT NULL REFERENCES vault_collections (id) ON DELETE CASCADE,
    member_id      TEXT    NOT NULL REFERENCES vault_org_members (id) ON DELETE CASCADE,
    read_only      INTEGER NOT NULL DEFAULT 0,
    hide_passwords INTEGER NOT NULL DEFAULT 0,  -- the apps hide them; the data is the same
    PRIMARY KEY (collection_id, member_id)
) STRICT;

CREATE INDEX vault_collection_members_member ON vault_collection_members (member_id);

CREATE TABLE vault_ciphers_new (
    id          TEXT    NOT NULL PRIMARY KEY,
    user_id     TEXT    REFERENCES vault_accounts (user_id) ON DELETE CASCADE,  -- a personal item's owner
    org_id      TEXT    REFERENCES vault_orgs (id) ON DELETE CASCADE,          -- or a shared item's organization
    type        INTEGER NOT NULL,               -- 1 login, 2 note, 3 card, 4 identity, 5 SSH key…
    data        TEXT    NOT NULL,               -- the client's encrypted fields, as JSON
    created_ms  INTEGER NOT NULL,
    revision_ms INTEGER NOT NULL,
    deleted_ms  INTEGER,                        -- in the vault's trash since
    CHECK ((user_id IS NULL) <> (org_id IS NULL))
) STRICT;

INSERT INTO vault_ciphers_new (id, user_id, type, data, created_ms, revision_ms, deleted_ms)
    SELECT id, user_id, type, data, created_ms, revision_ms, deleted_ms FROM vault_ciphers;

CREATE TABLE vault_migrate_prefs AS
    SELECT id AS cipher_id, user_id, folder_id, favorite FROM vault_ciphers WHERE folder_id IS NOT NULL OR favorite = 1;
CREATE TABLE vault_migrate_attachments AS SELECT * FROM vault_attachments;
DROP TABLE vault_attachments;
DROP TABLE vault_ciphers;
ALTER TABLE vault_ciphers_new RENAME TO vault_ciphers;

CREATE INDEX vault_ciphers_user ON vault_ciphers (user_id);
CREATE INDEX vault_ciphers_org ON vault_ciphers (org_id);

-- user_id: whose storage the file counts against (the uploader). It stays
-- when they leave, unset, so a shared item keeps its files.
CREATE TABLE vault_attachments (
    id         TEXT    NOT NULL PRIMARY KEY,   -- random, 20 hex characters
    cipher_id  TEXT    NOT NULL REFERENCES vault_ciphers (id) ON DELETE CASCADE,
    user_id    TEXT    REFERENCES vault_accounts (user_id) ON DELETE SET NULL,
    file_name  TEXT    NOT NULL,               -- encrypted
    key        TEXT,                           -- the file's key, encrypted
    size       INTEGER NOT NULL,               -- bytes (encrypted)
    uploaded   INTEGER NOT NULL DEFAULT 0,     -- the file is on disk
    created_ms INTEGER NOT NULL
) STRICT;

INSERT INTO vault_attachments (id, cipher_id, user_id, file_name, key, size, uploaded, created_ms)
    SELECT id, cipher_id, user_id, file_name, key, size, uploaded, created_ms FROM vault_migrate_attachments;
DROP TABLE vault_migrate_attachments;

CREATE INDEX vault_attachments_cipher ON vault_attachments (cipher_id);
CREATE INDEX vault_attachments_user ON vault_attachments (user_id);

-- Each user's own folder and favorite flag for an item.
CREATE TABLE vault_cipher_prefs (
    cipher_id TEXT    NOT NULL REFERENCES vault_ciphers (id) ON DELETE CASCADE,
    user_id   TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    folder_id TEXT    REFERENCES vault_folders (id) ON DELETE SET NULL,
    favorite  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (cipher_id, user_id)
) STRICT;

CREATE INDEX vault_cipher_prefs_folder ON vault_cipher_prefs (folder_id);

INSERT INTO vault_cipher_prefs (cipher_id, user_id, folder_id, favorite)
    SELECT cipher_id, user_id, folder_id, favorite FROM vault_migrate_prefs;
DROP TABLE vault_migrate_prefs;

CREATE TABLE vault_cipher_collections (
    cipher_id     TEXT NOT NULL REFERENCES vault_ciphers (id) ON DELETE CASCADE,
    collection_id TEXT NOT NULL REFERENCES vault_collections (id) ON DELETE CASCADE,
    PRIMARY KEY (cipher_id, collection_id)
) STRICT;

CREATE INDEX vault_cipher_collections_collection ON vault_cipher_collections (collection_id);

-- +goose Down
-- Shared items are lost; personal ones keep their owner's folder and favorite.
DROP TABLE vault_cipher_collections;

CREATE TABLE vault_ciphers_old (
    id          TEXT    NOT NULL PRIMARY KEY,
    user_id     TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    folder_id   TEXT    REFERENCES vault_folders (id) ON DELETE SET NULL,
    type        INTEGER NOT NULL,
    data        TEXT    NOT NULL,
    favorite    INTEGER NOT NULL DEFAULT 0,
    created_ms  INTEGER NOT NULL,
    revision_ms INTEGER NOT NULL,
    deleted_ms  INTEGER
) STRICT;

INSERT INTO vault_ciphers_old (id, user_id, folder_id, type, data, favorite, created_ms, revision_ms, deleted_ms)
    SELECT c.id, c.user_id, p.folder_id, c.type, c.data, COALESCE(p.favorite, 0), c.created_ms, c.revision_ms, c.deleted_ms
    FROM vault_ciphers c LEFT JOIN vault_cipher_prefs p ON p.cipher_id = c.id AND p.user_id = c.user_id
    WHERE c.user_id IS NOT NULL;

CREATE TABLE vault_migrate_attachments AS
    SELECT a.* FROM vault_attachments a JOIN vault_ciphers c ON c.id = a.cipher_id
    WHERE c.user_id IS NOT NULL AND a.user_id IS NOT NULL;
DROP TABLE vault_cipher_prefs;
DROP TABLE vault_attachments;
DROP TABLE vault_ciphers;
ALTER TABLE vault_ciphers_old RENAME TO vault_ciphers;
CREATE INDEX vault_ciphers_user ON vault_ciphers (user_id);

CREATE TABLE vault_attachments (
    id         TEXT    NOT NULL PRIMARY KEY,
    cipher_id  TEXT    NOT NULL REFERENCES vault_ciphers (id) ON DELETE CASCADE,
    user_id    TEXT    NOT NULL REFERENCES vault_accounts (user_id) ON DELETE CASCADE,
    file_name  TEXT    NOT NULL,
    key        TEXT,
    size       INTEGER NOT NULL,
    uploaded   INTEGER NOT NULL DEFAULT 0,
    created_ms INTEGER NOT NULL
) STRICT;
INSERT INTO vault_attachments SELECT id, cipher_id, user_id, file_name, key, size, uploaded, created_ms FROM vault_migrate_attachments;
DROP TABLE vault_migrate_attachments;
CREATE INDEX vault_attachments_cipher ON vault_attachments (cipher_id);
CREATE INDEX vault_attachments_user ON vault_attachments (user_id);

DROP TABLE vault_collection_members;
DROP TABLE vault_collections;
DROP TABLE vault_org_members;
DROP TABLE vault_orgs;
