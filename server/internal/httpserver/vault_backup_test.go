package httpserver

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault/vaulttest"
)

// deviceToken signs a desktop client in as the env's browser user, with
// the scopes given.
func (e *testEnv) deviceToken(t *testing.T, scopes ...string) string {
	t.Helper()
	p := newPKCE()
	b := defaultAuthorize(p)
	b.Scopes = scopes
	_, tok := e.exchange(t, e.approve(t, b), p)
	if tok.AccessToken == "" {
		t.Fatal("no device token")
	}
	return tok.AccessToken
}

// deviceJSON calls the API with a device token (no cookies).
func (e *testEnv) deviceJSON(t *testing.T, method, path, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func errCode(b []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	json.Unmarshal(b, &e)
	return e.Error
}

// TestVaultBackupAndRestore: the desktop client downloads the encrypted
// vault with the vault.backup permission, and restores items into it with
// the master password.
func TestVaultBackupAndRestore(t *testing.T) {
	e := newTestEnv(t)
	alice := newVaultUser(t, e, "alice")
	k := alice.acct.UserKey

	// A folder, a personal item in it, and a shared vault with an item.
	code, f := alice.app(t, "POST", "/api/folders", map[string]any{"name": vaulttest.EncryptString(k, "Work")})
	if code != 200 {
		t.Fatalf("folder: %d %v", code, f)
	}
	folderID := f["id"].(string)
	code, c := alice.app(t, "POST", "/api/ciphers", map[string]any{
		"type": 1, "name": vaulttest.EncryptString(k, "Mail"), "folderId": folderID,
		"login": map[string]any{"password": vaulttest.EncryptString(k, "pw")},
	})
	if code != 200 {
		t.Fatalf("cipher: %d %v", code, c)
	}
	org := vaulttest.NewOrg()
	code, res := alice.web(t, "POST", "/api/v1/vault/orgs", map[string]any{
		"name": "Family", "key": vaulttest.RSAWrap(alice.acct.PublicKey, org.Key.Bytes()),
		"public_key": org.PublicKey, "private_key": org.PrivateKey,
		"collection_name": vaulttest.EncryptString(org.Key, "Shared"),
	})
	if code != 201 {
		t.Fatalf("org: %d %v", code, res)
	}
	orgID := res["id"].(string)
	_, orgs := alice.web(t, "GET", "/api/v1/vault/orgs", nil)
	coll := orgs["orgs"].([]any)[0].(map[string]any)["collections"].([]any)[0].(map[string]any)["id"].(string)
	code, c = alice.app(t, "POST", "/api/ciphers/create", map[string]any{
		"cipher":        map[string]any{"type": 2, "name": vaulttest.EncryptString(org.Key, "Wifi"), "organizationId": orgID, "secureNote": map[string]any{"type": 0}},
		"collectionIds": []string{coll},
	})
	if code != 200 {
		t.Fatalf("shared cipher: %d %v", code, c)
	}

	// Without the permission, no backup.
	filesOnly := alice.e.deviceToken(t, "files")
	r, body := e.deviceJSON(t, "GET", "/api/v1/vault/backup", filesOnly, nil)
	if r.StatusCode != 403 || errCode(body) != "insufficient_scope" {
		t.Fatalf("backup without scope: %d %s", r.StatusCode, body)
	}
	r, body = e.deviceJSON(t, "POST", "/api/v1/vault/restore", filesOnly, map[string]any{"master_password_hash": alice.acct.PasswordHash})
	if r.StatusCode != 403 || errCode(body) != "insufficient_scope" {
		t.Fatalf("restore without scope: %d %s", r.StatusCode, body)
	}

	tok := alice.e.deviceToken(t, "files", "vault.backup")
	r, body = e.deviceJSON(t, "GET", "/api/v1/vault/backup", tok, nil)
	if r.StatusCode != 200 || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("backup: %d %s", r.StatusCode, body)
	}
	var b struct {
		Format     string `json:"format"`
		Version    int    `json:"version"`
		Email      string `json:"email"`
		KDF        struct{ Type, Iterations int }
		UserKey    string `json:"user_key"`
		PrivateKey string `json:"private_key"`
		Orgs       []struct{ ID, Name, Key string }
		Folders    []map[string]any `json:"folders"`
		Collection []map[string]any `json:"collections"`
		Ciphers    []map[string]any `json:"ciphers"`
	}
	if err := json.Unmarshal(body, &b); err != nil {
		t.Fatal(err)
	}
	if b.Format != "kumokeep-vault-backup" || b.Version != 1 || b.Email != "alice@example.com" ||
		b.KDF.Type != 0 || b.KDF.Iterations != vaultIterations ||
		b.UserKey != alice.acct.ProtectedUserKey || b.PrivateKey != alice.acct.EncryptedPrivateKey {
		t.Fatalf("backup header: %+v", b)
	}
	// The master password opens it all: user key, then the shared vault's.
	uk, err := vaulttest.Unlock("master password of alice", b.Email, b.KDF.Iterations, b.UserKey)
	if err != nil || string(uk.Bytes()) != string(k.Bytes()) {
		t.Fatalf("unlock: %v", err)
	}
	if len(b.Orgs) != 1 || b.Orgs[0].ID != orgID {
		t.Fatalf("orgs: %+v", b.Orgs)
	}
	if ok, err := vaulttest.RSAUnwrap(alice.acct.PrivateKey, b.Orgs[0].Key); err != nil || string(ok) != string(org.Key.Bytes()) {
		t.Fatalf("org key: %v", err)
	}
	if len(b.Folders) != 1 || len(b.Collection) != 1 || len(b.Ciphers) != 2 {
		t.Fatalf("contents: %d folders, %d collections, %d items", len(b.Folders), len(b.Collection), len(b.Ciphers))
	}
	if strings.Contains(string(body), "pw\"") || strings.Contains(string(body), "Wifi") {
		t.Fatal("plaintext in the backup")
	}

	// A user without a vault has nothing to back up.
	bob := *e
	jar, _ := cookiejar.New(nil)
	bob.client = &http.Client{Jar: jar}
	bob.loginAs(t, "bob")
	r, body = e.deviceJSON(t, "GET", "/api/v1/vault/backup", bob.deviceToken(t, "files", "vault.backup"), nil)
	if r.StatusCode != 404 {
		t.Fatalf("no vault: %d %s", r.StatusCode, body)
	}

	// Restore: the master password's hash is required, the items land in
	// the vault, into a new folder or an existing one.
	restore := map[string]any{
		"master_password_hash": "d3Jvbmc=",
		"ciphers": []any{
			map[string]any{"type": 1, "name": vaulttest.EncryptString(k, "Mail"), "login": map[string]any{}},
			map[string]any{"type": 1, "name": vaulttest.EncryptString(k, "Bank"), "folderId": folderID, "login": map[string]any{}},
		},
		"folders":             []any{map[string]any{"name": vaulttest.EncryptString(k, "Old")}},
		"folderRelationships": []any{map[string]any{"key": 0, "value": 0}},
	}
	r, body = e.deviceJSON(t, "POST", "/api/v1/vault/restore", tok, restore)
	if r.StatusCode != 403 || errCode(body) != "wrong_master_password" {
		t.Fatalf("wrong hash: %d %s", r.StatusCode, body)
	}
	restore["master_password_hash"] = alice.acct.PasswordHash
	r, body = e.deviceJSON(t, "POST", "/api/v1/vault/restore", tok, restore)
	if r.StatusCode != 204 {
		t.Fatalf("restore: %d %s", r.StatusCode, body)
	}
	s := alice.sync(t)
	var personal int
	inFolder := map[string]int{}
	for _, x := range s["ciphers"].([]any) {
		c := x.(map[string]any)
		if c["organizationId"] == nil {
			personal++
		}
		if fid, ok := c["folderId"].(string); ok {
			inFolder[fid]++
		}
	}
	if personal != 3 || len(s["folders"].([]any)) != 2 || inFolder[folderID] != 2 {
		t.Fatalf("after restore: %d personal items, folders %v, by folder %v", personal, s["folders"], inFolder)
	}
	var n int
	e.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE event = 'vault.restored'`).Scan(&n)
	if n != 1 {
		t.Fatalf("audit: %d", n)
	}

	// Items can't go into someone else's folder or a shared vault.
	carol := newVaultUser(t, e, "carol")
	_, bf := carol.app(t, "POST", "/api/folders", map[string]any{"name": vaulttest.EncryptString(carol.acct.UserKey, "Theirs")})
	for name, item := range map[string]map[string]any{
		"foreign folder": {"type": 1, "name": vaulttest.EncryptString(k, "X"), "folderId": bf["id"], "login": map[string]any{}},
		"shared vault":   {"type": 1, "name": vaulttest.EncryptString(k, "X"), "organizationId": orgID, "login": map[string]any{}},
	} {
		r, body = e.deviceJSON(t, "POST", "/api/v1/vault/restore", tok, map[string]any{
			"master_password_hash": alice.acct.PasswordHash, "ciphers": []any{item},
		})
		if r.StatusCode < 400 || r.StatusCode >= 500 {
			t.Fatalf("%s: %d %s", name, r.StatusCode, body)
		}
	}
	if s := alice.sync(t); len(s["ciphers"].([]any)) != 4 {
		t.Fatalf("a refused restore added items: %d", len(s["ciphers"].([]any)))
	}
}
