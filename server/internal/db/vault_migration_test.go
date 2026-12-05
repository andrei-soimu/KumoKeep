package db

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestVaultOrganizationsMigration moves existing items to the new layout
// (folder and favorite per user, attachments kept) and back.
func TestVaultOrganizationsMigration(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sub, _ := fs.Sub(migrations, "migrations")
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 12); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, username, email, password_hash, role, created_at, updated_at)
			VALUES ('u1', 'alice', 'a@example.com', 'x', 'user', 0, 0)`,
		`INSERT INTO vault_accounts (user_id, email, name, password_hash, kdf, kdf_iterations, user_key, public_key,
			private_key, security_stamp, revision_ms, created_at, updated_at)
			VALUES ('u1', 'a@example.com', 'Alice', 'h', 0, 600000, 'k', 'pub', 'priv', 's', 1, 0, 0)`,
		`INSERT INTO vault_folders (id, user_id, name, created_ms, revision_ms) VALUES ('f1', 'u1', 'enc', 1, 1)`,
		`INSERT INTO vault_ciphers (id, user_id, folder_id, type, data, favorite, created_ms, revision_ms)
			VALUES ('c1', 'u1', 'f1', 1, '{}', 1, 1, 2), ('c2', 'u1', NULL, 2, '{}', 0, 1, 2)`,
		`INSERT INTO vault_attachments (id, cipher_id, user_id, file_name, key, size, uploaded, created_ms)
			VALUES ('a1', 'c1', 'u1', 'n', 'k', 10, 1, 1)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := p.UpTo(ctx, 13); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRowContext(ctx, `SELECT count(*) FROM vault_ciphers WHERE user_id = 'u1' AND org_id IS NULL`).Scan(&n)
	if n != 2 {
		t.Fatalf("items after up: %d", n)
	}
	var folder string
	var fav bool
	if err := db.QueryRowContext(ctx, `SELECT folder_id, favorite FROM vault_cipher_prefs WHERE cipher_id = 'c1' AND user_id = 'u1'`).Scan(&folder, &fav); err != nil || folder != "f1" || !fav {
		t.Fatalf("prefs: %q %v %v", folder, fav, err)
	}
	db.QueryRowContext(ctx, `SELECT count(*) FROM vault_cipher_prefs`).Scan(&n)
	if n != 1 {
		t.Fatalf("prefs rows: %d", n)
	}
	db.QueryRowContext(ctx, `SELECT count(*) FROM vault_attachments WHERE cipher_id = 'c1' AND user_id = 'u1'`).Scan(&n)
	if n != 1 {
		t.Fatal("attachment lost")
	}
	// The rebuilt tables still cascade.
	if _, err := db.ExecContext(ctx, `DELETE FROM vault_ciphers WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM vault_attachments) + (SELECT count(*) FROM vault_cipher_prefs)`).Scan(&n)
	if n != 0 {
		t.Fatalf("not cascaded: %d", n)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO vault_cipher_prefs (cipher_id, user_id, folder_id, favorite) VALUES ('c2', 'u1', 'f1', 1)`); err != nil {
		t.Fatal(err)
	}

	if _, err := p.DownTo(ctx, 12); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT folder_id, favorite FROM vault_ciphers WHERE id = 'c2'`).Scan(&folder, &fav); err != nil || folder != "f1" || !fav {
		t.Fatalf("down: %q %v %v", folder, fav, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
}
