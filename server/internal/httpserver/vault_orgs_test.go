package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"slices"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault/vaulttest"
)

// vaultUser is a KumoKeep user with a vault, signed in to the web app (own
// cookies) and to an app (access token).
type vaultUser struct {
	e       *testEnv
	acct    vaulttest.Account
	access  string
	members map[string]any
}

func newVaultUser(t *testing.T, base *testEnv, name string) *vaultUser {
	t.Helper()
	e := *base
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	e.loginAs(t, name)
	a := vaulttest.NewAccount(name+"@example.com", "master password of "+name, vaultIterations)
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register %s: %d", name, r.StatusCode)
	}
	_, tok := e.vaultToken(t, login(a, a.PasswordHash))
	return &vaultUser{e: &e, acct: a, access: tok["access_token"].(string)}
}

// web calls the web app's API as this user.
func (u *vaultUser) web(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	b := ""
	if body != nil {
		raw, _ := json.Marshal(body)
		b = string(raw)
	}
	r := u.e.do(t, method, path, b, nil)
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

// app calls the vault as this user's app.
func (u *vaultUser) app(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	r, out := u.e.vaultJSON(t, method, path, body, u.access)
	return r.StatusCode, out
}

func (u *vaultUser) sync(t *testing.T) map[string]any {
	t.Helper()
	code, s := u.app(t, "GET", "/api/sync", nil)
	if code != 200 {
		t.Fatalf("sync: %d", code)
	}
	return s
}

func byID(list any, id string) map[string]any {
	for _, x := range list.([]any) {
		if m := x.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

// TestVaultOrganizations: alice makes a shared vault in the web app, adds
// bob, and they share items through collections with the apps' calls.
func TestVaultOrganizations(t *testing.T) {
	e := newTestEnv(t)
	alice, bob := newVaultUser(t, e, "alice"), newVaultUser(t, e, "bob")

	// Alice's browser makes the organization's keys.
	org := vaulttest.NewOrg()
	create := map[string]any{
		"name": "Family", "key": vaulttest.RSAWrap(alice.acct.PublicKey, org.Key.Bytes()),
		"public_key": org.PublicKey, "private_key": org.PrivateKey,
		"collection_name": vaulttest.EncryptString(org.Key, "Shared"),
	}
	bad := map[string]any{}
	for k, v := range create {
		bad[k] = v
	}
	bad["key"] = "2.not|an|rsa key"
	if code, _ := alice.web(t, "POST", "/api/v1/vault/orgs", bad); code != 400 {
		t.Fatalf("bad key accepted: %d", code)
	}
	code, res := alice.web(t, "POST", "/api/v1/vault/orgs", create)
	if code != 201 {
		t.Fatalf("create org: %d %v", code, res)
	}
	orgID := res["id"].(string)
	_, orgs := alice.web(t, "GET", "/api/v1/vault/orgs", nil)
	o := orgs["orgs"].([]any)[0].(map[string]any)
	shared := o["collections"].([]any)[0].(map[string]any)["id"].(string)
	if o["role"] != float64(0) || o["status"] != float64(2) || len(o["members"].([]any)) != 1 {
		t.Fatalf("org: %v", o)
	}
	code, res = alice.web(t, "POST", "/api/v1/vault/orgs/"+orgID+"/collections", map[string]any{"name": vaulttest.EncryptString(org.Key, "Private")})
	if code != 201 {
		t.Fatalf("collection: %d %v", code, res)
	}
	private := res["id"].(string)

	// Alice's app sees the organization, opens its key, and both collections.
	s := alice.sync(t)
	p := s["profile"].(map[string]any)["organizations"].([]any)[0].(map[string]any)
	key, err := vaulttest.RSAUnwrap(alice.acct.PrivateKey, p["key"].(string))
	if err != nil || string(key) != string(org.Key.Bytes()) || p["type"] != float64(0) || p["name"] != "Family" {
		t.Fatalf("profile org: %v %v", p, err)
	}
	// Newer apps read organizationsNew first and keep nothing if it's empty.
	if n := s["profile"].(map[string]any)["organizationsNew"].([]any); len(n) != 1 || n[0].(map[string]any)["id"] != p["id"] {
		t.Fatalf("organizationsNew: %v", n)
	}
	if len(s["collections"].([]any)) != 2 {
		t.Fatalf("collections: %v", s["collections"])
	}

	// Adding bob: only owners and admins look people up.
	if code, _ := bob.web(t, "GET", "/api/v1/vault/orgs/"+orgID+"/candidate?email=alice@example.com", nil); code != 404 {
		t.Fatalf("outsider looked up a member: %d", code)
	}
	if code, res := alice.web(t, "GET", "/api/v1/vault/orgs/"+orgID+"/candidate?email=nobody@example.com", nil); code != 404 || res["error"] != "vault_no_account" {
		t.Fatalf("unknown email: %d %v", code, res)
	}
	code, cand := alice.web(t, "GET", "/api/v1/vault/orgs/"+orgID+"/candidate?email=BOB@example.com", nil)
	if code != 200 || cand["public_key"] != bob.acct.PublicKey {
		t.Fatalf("candidate: %d %v", code, cand)
	}
	code, res = alice.web(t, "POST", "/api/v1/vault/orgs/"+orgID+"/members", map[string]any{
		"user_id": cand["user_id"], "role": 2, "key": vaulttest.RSAWrap(cand["public_key"].(string), org.Key.Bytes()),
		"collections": []any{map[string]any{"id": shared, "read_only": false, "hide_passwords": false}},
	})
	if code != 201 {
		t.Fatalf("add bob: %d %v", code, res)
	}
	bobMember := res["id"].(string)

	// Invited, bob's apps don't see it until he accepts.
	if len(bob.sync(t)["profile"].(map[string]any)["organizations"].([]any)) != 0 {
		t.Fatal("invitation shown in the apps")
	}
	_, orgs = bob.web(t, "GET", "/api/v1/vault/orgs", nil)
	if o := orgs["orgs"].([]any)[0].(map[string]any); o["status"] != float64(0) || o["members"] == nil {
		t.Fatalf("bob's invitation: %v", o)
	}
	if code, _ := bob.web(t, "POST", "/api/v1/vault/orgs/"+orgID+"/accept", nil); code != 204 {
		t.Fatalf("accept: %d", code)
	}
	s = bob.sync(t)
	p = s["profile"].(map[string]any)["organizations"].([]any)[0].(map[string]any)
	if key, err := vaulttest.RSAUnwrap(bob.acct.PrivateKey, p["key"].(string)); err != nil || string(key) != string(org.Key.Bytes()) || p["type"] != float64(2) {
		t.Fatalf("bob's org: %v %v", p, err)
	}
	if cs := s["collections"].([]any); len(cs) != 1 || cs[0].(map[string]any)["id"] != shared {
		t.Fatalf("bob's collections: %v", cs)
	}

	// Alice shares a personal item into the shared collection, re-encrypted
	// with the organization key; bob's app hears of it.
	hub := e.openHub(t, bob.access)
	_, item := alice.app(t, "POST", "/api/ciphers", map[string]any{
		"type": 2, "name": vaulttest.EncryptString(alice.acct.UserKey, "Wifi"), "secureNote": map[string]any{"type": 0}, "favorite": true,
	})
	itemID := item["id"].(string)
	sharedItem := func(name string, colls ...string) map[string]any {
		return map[string]any{
			"cipher": map[string]any{
				"type": 2, "name": vaulttest.EncryptString(org.Key, name), "secureNote": map[string]any{"type": 0},
				"organizationId": orgID, "favorite": true,
			},
			"collectionIds": colls,
		}
	}
	if code, _ := alice.app(t, "PUT", "/api/ciphers/"+itemID+"/share", sharedItem("Wifi", shared)); code != 200 {
		t.Fatalf("share: %d", code)
	}
	if m := hub.next(); m["Type"] != int64(1) || m["Payload"].(map[string]any)["OrganizationId"] != orgID || m["Payload"].(map[string]any)["UserId"] != nil {
		t.Fatalf("share notification: %v", m)
	}
	c := byID(bob.sync(t)["ciphers"], itemID)
	if c == nil || c["organizationId"] != orgID || c["edit"] != true || c["favorite"] != false {
		t.Fatalf("bob's shared item: %v", c)
	}
	if name, err := vaulttest.DecryptString(org.Key, c["name"].(string)); err != nil || name != "Wifi" {
		t.Fatalf("shared name: %q %v", name, err)
	}
	if c := byID(alice.sync(t)["ciphers"], itemID); c["favorite"] != true || !slices.Equal(toStrings(c["collectionIds"]), []string{shared}) {
		t.Fatalf("alice's shared item: %v", c)
	}
	if code, _ := alice.app(t, "PUT", "/api/ciphers/"+itemID+"/share", sharedItem("Wifi", shared)); code != 400 {
		t.Fatalf("shared twice: %d", code)
	}

	// Items in a collection bob isn't given stay out of his reach.
	code, res = alice.app(t, "POST", "/api/ciphers/create", sharedItem("Bank", private))
	if code != 200 {
		t.Fatalf("create in org: %d %v", code, res)
	}
	bankID := res["id"].(string)
	if code, _ := bob.app(t, "GET", "/api/ciphers/"+bankID, nil); code != 404 {
		t.Fatalf("bob reads a private collection: %d", code)
	}
	if code, _ := bob.app(t, "POST", "/api/ciphers/create", sharedItem("Sneaky", private)); code != 400 {
		t.Fatalf("bob writes to a private collection: %d", code)
	}
	if code, _ := bob.app(t, "POST", "/api/ciphers/create", sharedItem("Bike lock", shared)); code != 200 {
		t.Fatalf("bob creates in his collection: %d", code)
	}
	// His favorite is his own.
	if code, _ := bob.app(t, "PUT", "/api/ciphers/"+itemID+"/partial", map[string]any{"favorite": true}); code != 200 {
		t.Fatalf("partial: %d", code)
	}

	// Read-only with hidden passwords: bob sees but can't change.
	if code, _ := alice.web(t, "PUT", "/api/v1/vault/orgs/"+orgID+"/members/"+bobMember, map[string]any{
		"role": 2, "collections": []any{map[string]any{"id": shared, "read_only": true, "hide_passwords": true}},
	}); code != 204 {
		t.Fatalf("update bob: %d", code)
	}
	c = byID(bob.sync(t)["ciphers"], itemID)
	if c["edit"] != false || c["viewPassword"] != false || c["favorite"] != true {
		t.Fatalf("read-only item: %v", c)
	}
	if code, _ := bob.app(t, "PUT", "/api/ciphers/"+itemID, sharedItem("Changed")["cipher"]); code != 400 {
		t.Fatalf("bob edits read-only: %d", code)
	}
	if code, _ := bob.app(t, "PUT", "/api/ciphers/"+itemID+"/delete", nil); code != 400 {
		t.Fatalf("bob trashes read-only: %d", code)
	}
	if code, _ := bob.app(t, "PUT", "/api/ciphers/"+itemID+"/collections_v2", map[string]any{"collectionIds": []string{}}); code != 400 {
		t.Fatalf("bob moves read-only: %d", code)
	}
	// Alice edits (as the apps do, with the organization) and moves it.
	if code, _ := alice.app(t, "PUT", "/api/ciphers/"+itemID, sharedItem("Wifi 5G")["cipher"]); code != 200 {
		t.Fatalf("alice edits: %d", code)
	}
	code, res = alice.app(t, "PUT", "/api/ciphers/"+itemID+"/collections_v2", map[string]any{"collectionIds": []string{private}})
	if code != 200 || res["unavailable"] != false {
		t.Fatalf("move: %d %v", code, res)
	}
	if byID(bob.sync(t)["ciphers"], itemID) != nil {
		t.Fatal("bob still sees the moved item")
	}

	// Roles: an admin can't make owners; the last owner can't leave or be demoted.
	alice.web(t, "PUT", "/api/v1/vault/orgs/"+orgID+"/members/"+bobMember, map[string]any{"role": 1, "collections": []any{}})
	var aliceMember string
	_, orgs = alice.web(t, "GET", "/api/v1/vault/orgs", nil)
	for _, m := range orgs["orgs"].([]any)[0].(map[string]any)["members"].([]any) {
		if mm := m.(map[string]any); mm["email"] == "alice@example.com" {
			aliceMember = mm["id"].(string)
		}
	}
	if code, _ := bob.web(t, "PUT", "/api/v1/vault/orgs/"+orgID+"/members/"+bobMember, map[string]any{"role": 0, "collections": []any{}}); code != 403 {
		t.Fatalf("admin made himself owner: %d", code)
	}
	if code, _ := bob.web(t, "DELETE", "/api/v1/vault/orgs/"+orgID+"/members/"+aliceMember, nil); code != 403 {
		t.Fatalf("admin removed the owner: %d", code)
	}
	if code, _ := alice.web(t, "POST", "/api/v1/vault/orgs/"+orgID+"/leave", nil); code != 409 {
		t.Fatalf("last owner left: %d", code)
	}
	// As an admin bob sees every collection.
	if byID(bob.sync(t)["ciphers"], bankID) == nil {
		t.Fatal("admin doesn't see all items")
	}

	// Bob leaves from his app; alice deletes the organization.
	if code, _ := bob.app(t, "POST", "/api/organizations/"+orgID+"/leave", nil); code != 200 {
		t.Fatalf("leave: %d", code)
	}
	if s := bob.sync(t); len(s["ciphers"].([]any)) != 0 || len(s["collections"].([]any)) != 0 {
		t.Fatalf("bob after leaving: %v", s["ciphers"])
	}
	wrong := vaulttest.PasswordHash(vaulttest.MasterKey("nope", alice.acct.Email, vaultIterations), "nope")
	if code, _ := alice.web(t, "DELETE", "/api/v1/vault/orgs/"+orgID, map[string]any{"master_password_hash": wrong}); code != 403 {
		t.Fatalf("delete with a wrong password: %d", code)
	}
	if code, _ := alice.web(t, "DELETE", "/api/v1/vault/orgs/"+orgID, map[string]any{"master_password_hash": alice.acct.PasswordHash}); code != 204 {
		t.Fatalf("delete org: %d", code)
	}
	if s := alice.sync(t); len(s["ciphers"].([]any)) != 0 || len(s["profile"].(map[string]any)["organizations"].([]any)) != 0 {
		t.Fatalf("alice after delete: %v", s["ciphers"])
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}
