package httpserver

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault/vaulttest"
)

const vaultIterations = 100_000

type vaultClient struct {
	e       *testEnv
	t       *testing.T
	access  string
	refresh string
}

func (e *testEnv) vaultJSON(t *testing.T, method, path string, body any, token string) (*http.Response, map[string]any) {
	t.Helper()
	b := ""
	if body != nil {
		raw, _ := json.Marshal(body)
		b = string(raw)
	}
	hdr := map[string]string{}
	if token != "" {
		hdr["Authorization"] = "Bearer " + token
	}
	r := e.do(t, method, "/vault"+path, b, hdr)
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	return r, out
}

func (e *testEnv) vaultToken(t *testing.T, form url.Values) (*http.Response, map[string]any) {
	t.Helper()
	r := e.do(t, "POST", "/vault/identity/connect/token", form.Encode(), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	})
	var out map[string]any
	json.NewDecoder(r.Body).Decode(&out)
	return r, out
}

// registerVault creates a vault account the way a current app does.
func (e *testEnv) registerVault(t *testing.T, a vaulttest.Account) *http.Response {
	t.Helper()
	r := e.do(t, "POST", "/vault/identity/accounts/register/send-verification-email",
		`{"email":"`+a.Email+`","name":"Alice","receiveMarketingEmails":false}`, map[string]string{"Accept": "application/json"})
	if r.StatusCode != 200 {
		return r
	}
	var token string
	json.NewDecoder(r.Body).Decode(&token)
	kdf := map[string]any{"kdfType": 0, "iterations": a.Iterations}
	email := strings.ToLower(a.Email)
	r, _ = e.vaultJSON(t, "POST", "/identity/accounts/register/finish", map[string]any{
		"email": a.Email, "emailVerificationToken": token, "masterPasswordHint": "the usual",
		"masterPasswordAuthentication": map[string]any{"kdf": kdf, "salt": email, "masterPasswordAuthenticationHash": a.PasswordHash},
		"masterPasswordUnlock":         map[string]any{"kdf": kdf, "salt": email, "masterKeyWrappedUserKey": a.ProtectedUserKey},
		"userAsymmetricKeys":           map[string]any{"publicKey": a.PublicKey, "encryptedPrivateKey": a.EncryptedPrivateKey},
	}, "")
	return r
}

func login(a vaulttest.Account, hash string) url.Values {
	return url.Values{
		"grant_type": {"password"}, "username": {a.Email}, "password": {hash}, "scope": {"api offline_access"},
		"client_id": {"cli"}, "deviceType": {"25"}, "deviceIdentifier": {"dev-1"}, "deviceName": {"linux"},
	}
}

func TestVaultFlow(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	a := vaulttest.NewAccount("Alice@Example.com", "correct horse battery staple", vaultIterations)

	st := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/vault", "", nil))
	if st["enabled"] != false || st["registration_open"] != nil || !strings.HasSuffix(st["server_url"].(string), "/vault") {
		t.Fatalf("status before: %v", st)
	}

	// No account can be made until the user allows it in the web app.
	if r := e.registerVault(t, a); r.StatusCode != 400 {
		t.Fatalf("registration without a window: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/v1/vault/registration", "", nil); r.StatusCode != 200 {
		t.Fatalf("open registration: %d", r.StatusCode)
	}
	// Someone else's email still can't register.
	other := vaulttest.NewAccount("mallory@example.com", "whatever whatever", vaultIterations)
	if r := e.registerVault(t, other); r.StatusCode != 400 {
		t.Fatalf("stranger registered: %d", r.StatusCode)
	}

	// Prelogin doesn't tell known and unknown emails apart.
	_, pre := e.vaultJSON(t, "POST", "/identity/accounts/prelogin", map[string]string{"email": "nobody@example.com"}, "")
	if pre["kdf"] != float64(0) || pre["kdfIterations"] != float64(600000) {
		t.Fatalf("prelogin unknown: %v", pre)
	}

	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register: %d %v", r.StatusCode, decodeJSONBody[map[string]any](t, r))
	}
	if r := e.registerVault(t, a); r.StatusCode != 400 {
		t.Fatalf("registered twice: %d", r.StatusCode)
	}
	_, pre = e.vaultJSON(t, "POST", "/identity/accounts/prelogin", map[string]string{"email": "ALICE@example.com"}, "")
	if pre["kdfIterations"] != float64(vaultIterations) {
		t.Fatalf("prelogin: %v", pre)
	}

	// Sign in: a wrong hash is refused like an unknown account.
	r, bad := e.vaultToken(t, login(a, vaulttest.PasswordHash(a.MasterKey, "wrong")))
	if r.StatusCode != 400 || bad["error"] != "invalid_grant" {
		t.Fatalf("wrong password: %d %v", r.StatusCode, bad)
	}
	r, tok := e.vaultToken(t, login(a, a.PasswordHash))
	if r.StatusCode != 200 {
		t.Fatalf("sign in: %d %v", r.StatusCode, tok)
	}
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)
	userKey, err := vaulttest.Unlock(a.Password, a.Email, vaultIterations, tok["Key"].(string))
	if err != nil || string(userKey.Bytes()) != string(a.UserKey.Bytes()) {
		t.Fatalf("unlock: %v", err)
	}

	// The apps' Devices page: the list, and this device by its identifier.
	_, devs := e.vaultJSON(t, "GET", "/api/devices", nil, access)
	if d := devs["data"].([]any); len(d) != 1 || d[0].(map[string]any)["identifier"] != "dev-1" || d[0].(map[string]any)["lastActivityDate"] == nil {
		t.Fatalf("devices: %v", devs)
	}
	if r, d := e.vaultJSON(t, "GET", "/api/devices/identifier/dev-1", nil, access); r.StatusCode != 200 || d["name"] != "linux" || d["object"] != "device" {
		t.Fatalf("device by identifier: %d %v", r.StatusCode, d)
	}
	if r, _ := e.vaultJSON(t, "GET", "/api/devices/identifier/someone-else", nil, access); r.StatusCode != 404 {
		t.Fatalf("unknown device: %d", r.StatusCode)
	}
	der, err := vaulttest.Decrypt(userKey, tok["PrivateKey"].(string))
	if _, err2 := x509.ParsePKCS8PrivateKey(der); err != nil || err2 != nil {
		t.Fatalf("private key: %v %v", err, err2)
	}
	unlock := tok["UserDecryptionOptions"].(map[string]any)["MasterPasswordUnlock"].(map[string]any)
	if unlock["Salt"] != "alice@example.com" || unlock["MasterKeyWrappedUserKey"] != tok["Key"] {
		t.Fatalf("unlock options: %v", unlock)
	}
	// The apps read the access token's claims.
	payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(access, ".")[1])
	var claims map[string]any
	json.Unmarshal(payload, &claims)
	if claims["email"] != "alice@example.com" || claims["premium"] != true || claims["sub"] == "" {
		t.Fatalf("claims: %v", claims)
	}

	_, sync := e.vaultJSON(t, "GET", "/api/sync?excludeDomains=true", nil, access)
	profile := sync["profile"].(map[string]any)
	if profile["email"] != "alice@example.com" || profile["name"] != "Alice" || len(sync["ciphers"].([]any)) != 0 {
		t.Fatalf("sync: %v", sync)
	}
	if r, _ := e.vaultJSON(t, "GET", "/api/sync", nil, "nonsense"); r.StatusCode != 401 {
		t.Fatalf("bad token: %d", r.StatusCode)
	}

	// Folders and items hold only ciphertext.
	_, folder := e.vaultJSON(t, "POST", "/api/folders", map[string]string{"name": vaulttest.EncryptString(userKey, "Work")}, access)
	folderID := folder["id"].(string)
	item := map[string]any{
		"type": 1, "folderId": folderID, "favorite": false, "reprompt": 0,
		"name":  vaulttest.EncryptString(userKey, "Mail"),
		"notes": nil,
		"login": map[string]any{
			"username": vaulttest.EncryptString(userKey, "alice"),
			"password": vaulttest.EncryptString(userKey, "s3cret!"),
			"uris":     []any{map[string]any{"uri": vaulttest.EncryptString(userKey, "https://mail.example.com"), "match": nil}},
		},
	}
	r, created := e.vaultJSON(t, "POST", "/api/ciphers", item, access)
	if r.StatusCode != 200 || created["folderId"] != folderID || created["object"] != "cipherDetails" {
		t.Fatalf("create: %d %v", r.StatusCode, created)
	}
	id := created["id"].(string)
	pw, err := vaulttest.DecryptString(userKey, created["login"].(map[string]any)["password"].(string))
	if err != nil || pw != "s3cret!" {
		t.Fatalf("password round trip: %q %v", pw, err)
	}
	if created["login"].(map[string]any)["uri"] == nil {
		t.Fatalf("legacy uri missing: %v", created["login"])
	}
	if r, _ := e.vaultJSON(t, "POST", "/api/ciphers", map[string]any{"type": 1, "name": "x", "organizationId": "org"}, access); r.StatusCode != 400 {
		t.Fatalf("organization item accepted: %d", r.StatusCode)
	}
	if r, _ := e.vaultJSON(t, "POST", "/api/ciphers", map[string]any{"type": 1, "name": "x", "folderId": "missing"}, access); r.StatusCode != 400 {
		t.Fatalf("unknown folder accepted: %d", r.StatusCode)
	}

	// An edit made from an older copy is refused, so nothing is lost.
	item["name"] = vaulttest.EncryptString(userKey, "Mail (old)")
	item["lastKnownRevisionDate"] = "2020-01-01T00:00:00.000Z"
	if r, body := e.vaultJSON(t, "PUT", "/api/ciphers/"+id, item, access); r.StatusCode != 400 || !strings.Contains(body["message"].(string), "out of date") {
		t.Fatalf("stale update: %d %v", r.StatusCode, body)
	}
	item["lastKnownRevisionDate"] = created["revisionDate"]
	item["name"] = vaulttest.EncryptString(userKey, "Mail (new)")
	if r, _ := e.vaultJSON(t, "PUT", "/api/ciphers/"+id, item, access); r.StatusCode != 200 {
		t.Fatalf("update: %d", r.StatusCode)
	}
	if _, p := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/partial", map[string]any{"folderId": nil, "favorite": true}, access); p["favorite"] != true || p["folderId"] != nil {
		t.Fatalf("partial: %v", p)
	}

	// Trash, restore, import, bulk delete.
	e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/delete", nil, access)
	_, sync = e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if c := sync["ciphers"].([]any)[0].(map[string]any); c["deletedDate"] == nil {
		t.Fatalf("soft delete: %v", c)
	}
	if _, rest := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/restore", nil, access); rest["deletedDate"] != nil {
		t.Fatalf("restore: %v", rest)
	}

	// Archive: one item (the mobile app) and several (the browser
	// extension); an edit keeps it archived; items in the trash can't be.
	if r, a := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/archive", nil, access); r.StatusCode != 200 || a["archivedDate"] == nil || a["id"] != id || a["favorite"] != true {
		t.Fatalf("archive: %d %v", r.StatusCode, a)
	}
	_, sync = e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if c := sync["ciphers"].([]any)[0].(map[string]any); c["archivedDate"] == nil {
		t.Fatalf("archived in sync: %v", c)
	}
	if _, p := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/partial", map[string]any{"folderId": nil, "favorite": true}, access); p["archivedDate"] == nil {
		t.Fatalf("partial unarchived: %v", p)
	}
	r, un := e.vaultJSON(t, "PUT", "/api/ciphers/unarchive", map[string]any{"ids": []string{id}}, access)
	if d := un["data"].([]any); r.StatusCode != 200 || len(d) != 1 || d[0].(map[string]any)["archivedDate"] != nil {
		t.Fatalf("unarchive: %d %v", r.StatusCode, un)
	}
	if r, a := e.vaultJSON(t, "PUT", "/api/ciphers/archive", map[string]any{"ids": []string{id}}, access); r.StatusCode != 200 || a["data"].([]any)[0].(map[string]any)["archivedDate"] == nil {
		t.Fatalf("bulk archive: %d %v", r.StatusCode, a)
	}
	if r, _ := e.vaultJSON(t, "PUT", "/api/ciphers/missing/archive", nil, access); r.StatusCode != 404 {
		t.Fatalf("archive missing: %d", r.StatusCode)
	}
	e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/unarchive", nil, access)
	e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/delete", nil, access)
	if r, _ := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/archive", nil, access); r.StatusCode != 400 {
		t.Fatalf("archived from the trash: %d", r.StatusCode)
	}
	e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/restore", nil, access)
	note := map[string]any{"type": 2, "name": vaulttest.EncryptString(userKey, "Wi-Fi"), "notes": vaulttest.EncryptString(userKey, "pw: hunter2"), "secureNote": map[string]any{"type": 0}}
	r, _ = e.vaultJSON(t, "POST", "/api/ciphers/import", map[string]any{
		"ciphers": []any{note, note}, "folders": []any{map[string]string{"name": vaulttest.EncryptString(userKey, "Home")}},
		"folderRelationships": []any{map[string]int{"key": 1, "value": 0}},
	}, access)
	if r.StatusCode != 200 {
		t.Fatalf("import: %d", r.StatusCode)
	}
	_, sync = e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if len(sync["ciphers"].([]any)) != 3 || len(sync["folders"].([]any)) != 2 {
		t.Fatalf("after import: %d ciphers, %d folders", len(sync["ciphers"].([]any)), len(sync["folders"].([]any)))
	}
	var ids []string
	for _, c := range sync["ciphers"].([]any) {
		if c.(map[string]any)["type"] == float64(2) {
			ids = append(ids, c.(map[string]any)["id"].(string))
		}
	}
	e.vaultJSON(t, "POST", "/api/ciphers/delete", map[string]any{"ids": ids}, access)
	e.vaultJSON(t, "DELETE", "/api/folders/"+folderID, nil, access)
	_, sync = e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if len(sync["ciphers"].([]any)) != 1 || len(sync["folders"].([]any)) != 1 {
		t.Fatalf("after deletes: %v", sync)
	}

	// The web app shows the vault and its apps, and can sign one out.
	st = decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/vault", "", nil))
	devices := st["devices"].([]any)
	if st["enabled"] != true || st["items"] != float64(1) || len(devices) != 1 || devices[0].(map[string]any)["type"] != "LinuxCLI" {
		t.Fatalf("status after: %v", st)
	}

	// Refresh, then signing out the device ends both tokens.
	r, ref := e.vaultToken(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {"cli"}})
	if r.StatusCode != 200 || ref["access_token"] == "" {
		t.Fatalf("refresh: %d %v", r.StatusCode, ref)
	}
	deviceID := devices[0].(map[string]any)["id"].(string)
	if r := e.do(t, "DELETE", "/api/v1/vault/devices/"+deviceID, "", nil); r.StatusCode != 204 {
		t.Fatalf("sign out device: %d", r.StatusCode)
	}
	if r, _ := e.vaultJSON(t, "GET", "/api/sync", nil, ref["access_token"].(string)); r.StatusCode != 401 {
		t.Fatalf("access after sign-out: %d", r.StatusCode)
	}
	if r, body := e.vaultToken(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}); r.StatusCode != 400 || body["error"] != "invalid_grant" {
		t.Fatalf("refresh after sign-out: %d %v", r.StatusCode, body)
	}

	// Browser extensions call from their own origin: preflight and POST work.
	r = e.do(t, "OPTIONS", "/vault/identity/connect/token", "", map[string]string{
		"Origin": "chrome-extension://abcdef", "Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "content-type",
	})
	if r.StatusCode != 204 || r.Header.Get("Access-Control-Allow-Origin") != "chrome-extension://abcdef" {
		t.Fatalf("preflight: %d %v", r.StatusCode, r.Header)
	}
	f := login(a, a.PasswordHash)
	f.Set("deviceIdentifier", "ext-1")
	r = e.do(t, "POST", "/vault/identity/connect/token", f.Encode(), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "Origin": "chrome-extension://abcdef", "Sec-Fetch-Site": "cross-site",
	})
	if r.StatusCode != 200 {
		t.Fatalf("extension sign-in: %d", r.StatusCode)
	}

	// Another user can't see Alice's items.
	e.do(t, "POST", "/api/v1/auth/logout", "", nil)
	e.loginAs(t, "bob")
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	bob := vaulttest.NewAccount("bob@example.com", "bob's long password", vaultIterations)
	if r := e.registerVault(t, bob); r.StatusCode != 200 {
		t.Fatalf("bob register: %d", r.StatusCode)
	}
	f = login(bob, bob.PasswordHash)
	_, btok := e.vaultToken(t, f)
	if r, _ := e.vaultJSON(t, "GET", "/api/ciphers/"+id, nil, btok["access_token"].(string)); r.StatusCode != 404 {
		t.Fatalf("bob reads alice's item: %d", r.StatusCode)
	}
	if r, _ := e.vaultJSON(t, "PUT", "/api/ciphers/"+id+"/delete", nil, btok["access_token"].(string)); r.StatusCode != 404 {
		t.Fatalf("bob deletes alice's item: %d", r.StatusCode)
	}
}

// TestVaultMasterPassword changes the master password from the web app the
// way the browser does it, then signs in to an app with the new one.
func TestVaultMasterPassword(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	a := vaulttest.NewAccount("alice@example.com", "correct horse battery staple", vaultIterations)
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	_, tok := e.vaultToken(t, login(a, a.PasswordHash))
	access := tok["access_token"].(string)
	_, item := e.vaultJSON(t, "POST", "/api/ciphers", map[string]any{
		"type": 2, "name": vaulttest.EncryptString(a.UserKey, "Note"), "secureNote": map[string]any{"type": 0},
		"notes": vaulttest.EncryptString(a.UserKey, "kept across the change"),
	}, access)

	st := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/vault", "", nil))
	kdf := st["kdf"].(map[string]any)
	if kdf["type"] != float64(0) || kdf["iterations"] != float64(vaultIterations) || st["email"] != "alice@example.com" {
		t.Fatalf("status kdf: %v", st)
	}

	body := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	wrong := vaulttest.PasswordHash(vaulttest.MasterKey("nope", a.Email, vaultIterations), "nope")
	if r := e.do(t, "POST", "/api/v1/vault/unlock-key", body(map[string]string{"master_password_hash": wrong}), nil); r.StatusCode != 403 {
		t.Fatalf("unlock key with a wrong password: %d", r.StatusCode)
	}
	r := e.do(t, "POST", "/api/v1/vault/unlock-key", body(map[string]string{"master_password_hash": a.PasswordHash}), nil)
	wrapped := decodeJSONBody[map[string]string](t, r)["user_key"]
	userKey, err := vaulttest.Unlock(a.Password, a.Email, vaultIterations, wrapped)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}

	const newPassword = "a brand new master password"
	newMaster := vaulttest.MasterKey(newPassword, a.Email, vaultIterations)
	change := map[string]string{
		"master_password_hash":     a.PasswordHash,
		"new_master_password_hash": vaulttest.PasswordHash(newMaster, newPassword),
		"user_key":                 vaulttest.Encrypt(vaulttest.Stretch(newMaster), userKey.Bytes()),
		"hint":                     "new hint",
	}
	for name, bad := range map[string]map[string]string{
		"wrong current password": {"master_password_hash": wrong},
		"malformed key":          {"user_key": "2.abc|def|ghi"},
		"key too short":          {"user_key": vaulttest.Encrypt(vaulttest.Stretch(newMaster), userKey.Enc)},
		"malformed hash":         {"new_master_password_hash": "short"},
	} {
		req := map[string]string{}
		for k, v := range change {
			req[k] = v
		}
		for k, v := range bad {
			req[k] = v
		}
		if r := e.do(t, "PUT", "/api/v1/vault/master-password", body(req), nil); r.StatusCode < 400 {
			t.Fatalf("%s accepted: %d", name, r.StatusCode)
		}
	}
	if r := e.do(t, "PUT", "/api/v1/vault/master-password", body(change), nil); r.StatusCode != 204 {
		t.Fatalf("change: %d %v", r.StatusCode, decodeJSONBody[map[string]any](t, r))
	}

	// Every app is signed out, and the old password no longer works.
	if r, _ := e.vaultJSON(t, "GET", "/api/sync", nil, access); r.StatusCode != 401 {
		t.Fatalf("old access token still works: %d", r.StatusCode)
	}
	if _, ref := e.vaultToken(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok["refresh_token"].(string)}}); ref["access_token"] != nil {
		t.Fatal("old refresh token still works")
	}
	if r, _ := e.vaultToken(t, login(a, a.PasswordHash)); r.StatusCode != 400 {
		t.Fatalf("old password still signs in: %d", r.StatusCode)
	}
	if st := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/vault", "", nil)); len(st["devices"].([]any)) != 0 {
		t.Fatalf("devices left: %v", st["devices"])
	}

	// The new password unlocks the same user key, so the items still open.
	_, tok = e.vaultToken(t, login(a, change["new_master_password_hash"]))
	if tok["access_token"] == nil {
		t.Fatalf("sign in with the new password: %v", tok)
	}
	got, err := vaulttest.Unlock(newPassword, a.Email, vaultIterations, tok["Key"].(string))
	if err != nil || string(got.Bytes()) != string(a.UserKey.Bytes()) {
		t.Fatalf("unlock with the new password: %v", err)
	}
	_, sync := e.vaultJSON(t, "GET", "/api/sync", nil, tok["access_token"].(string))
	c := sync["ciphers"].([]any)[0].(map[string]any)
	if note, err := vaulttest.DecryptString(got, c["notes"].(string)); err != nil || note != "kept across the change" || c["id"] != item["id"] {
		t.Fatalf("item after the change: %q %v", note, err)
	}
	_, pre := e.vaultJSON(t, "POST", "/identity/accounts/prelogin", map[string]string{"email": a.Email}, "")
	if pre["kdfIterations"] != float64(vaultIterations) {
		t.Fatalf("kdf changed: %v", pre)
	}
}

// TestVaultTwoFactor sets up an authenticator in the web app and signs in
// to an app with codes, a remembered device and the recovery code.
func TestVaultTwoFactor(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	a := vaulttest.NewAccount("alice@example.com", "correct horse battery staple", vaultIterations)
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	_, tok := e.vaultToken(t, login(a, a.PasswordHash))
	access := tok["access_token"].(string)
	body := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	master := body(map[string]string{"master_password_hash": a.PasswordHash})
	wrong := body(map[string]string{"master_password_hash": vaulttest.PasswordHash(a.MasterKey, "nope")})

	// Codes are checked against fixed steps; stay clear of a step boundary.
	if time.Now().Unix()%30 > 25 {
		time.Sleep(6 * time.Second)
	}
	step := time.Now().Unix() / 30

	if r := e.do(t, "POST", "/api/v1/vault/two-factor/setup", wrong, nil); r.StatusCode != 403 {
		t.Fatalf("setup with a wrong password: %d", r.StatusCode)
	}
	setup := decodeJSONBody[map[string]any](t, e.do(t, "POST", "/api/v1/vault/two-factor/setup", master, nil))
	secret := setup["secret"].(string)
	qr := setup["qr"].(map[string]any)
	if size := int(qr["size"].(float64)); size < 21 || len(qr["modules"].(string)) != size*size ||
		!strings.HasPrefix(setup["uri"].(string), "otpauth://totp/KumoKeep:alice@example.com?") {
		t.Fatalf("setup: %v", setup)
	}
	r := e.do(t, "POST", "/api/v1/vault/two-factor", body(map[string]string{"code": "000000"}), nil)
	if r.StatusCode != 400 || decodeJSONBody[map[string]any](t, r)["error"] != "wrong_two_factor_code" {
		t.Fatalf("enable with a wrong code: %d", r.StatusCode)
	}
	r = e.do(t, "POST", "/api/v1/vault/two-factor", body(map[string]string{"code": vaulttest.TOTP(secret, step)}), nil)
	recovery := decodeJSONBody[map[string]string](t, r)["recovery_code"]
	if r.StatusCode != 200 || len(strings.ReplaceAll(recovery, " ", "")) != 32 {
		t.Fatalf("enable: %d %q", r.StatusCode, recovery)
	}
	if st := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/vault", "", nil)); st["two_factor"] != true {
		t.Fatalf("status: %v", st["two_factor"])
	}
	_, sync := e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if sync["profile"].(map[string]any)["twoFactorEnabled"] != true {
		t.Fatal("profile doesn't say two-step login is on")
	}
	if r := e.do(t, "POST", "/api/v1/vault/two-factor/setup", master, nil); r.StatusCode != 400 {
		t.Fatalf("second setup: %d", r.StatusCode)
	}

	// The password alone now gets "two factor required".
	r, need := e.vaultToken(t, login(a, a.PasswordHash))
	if r.StatusCode != 400 || need["error"] != "invalid_grant" || need["access_token"] != nil {
		t.Fatalf("no code: %d %v", r.StatusCode, need)
	}
	if _, ok := need["TwoFactorProviders2"].(map[string]any)["0"]; !ok {
		t.Fatalf("providers: %v", need)
	}
	withCode := func(device, provider, code, remember string) url.Values {
		f := login(a, a.PasswordHash)
		f.Set("deviceIdentifier", device)
		f.Set("twoFactorProvider", provider)
		f.Set("twoFactorToken", code)
		f.Set("twoFactorRemember", remember)
		return f
	}
	// The code used to turn it on can't be used again.
	if r, _ := e.vaultToken(t, withCode("dev-1", "0", vaulttest.TOTP(secret, step), "0")); r.StatusCode != 400 {
		t.Fatalf("replayed code: %d", r.StatusCode)
	}
	if r, _ := e.vaultToken(t, withCode("dev-1", "0", vaulttest.TOTP(secret, step+5), "0")); r.StatusCode != 400 {
		t.Fatalf("code from the future: %d", r.StatusCode)
	}
	r, ok := e.vaultToken(t, withCode("dev-1", "0", vaulttest.TOTP(secret, step+1), "1"))
	remember, _ := ok["TwoFactorToken"].(string)
	if r.StatusCode != 200 || ok["access_token"] == nil || remember == "" {
		t.Fatalf("sign in with a code: %d %v", r.StatusCode, ok)
	}
	// The remembered device skips the code; another device can't use its token.
	if r, _ := e.vaultToken(t, withCode("dev-1", "5", remember, "0")); r.StatusCode != 200 {
		t.Fatalf("remembered device: %d", r.StatusCode)
	}
	if r, _ := e.vaultToken(t, withCode("dev-2", "5", remember, "0")); r.StatusCode != 400 {
		t.Fatalf("remember token on another device: %d", r.StatusCode)
	}

	// The recovery code (any case and spacing) signs in and turns it off.
	if r, _ := e.vaultToken(t, withCode("dev-2", "8", "AAAA BBBB", "0")); r.StatusCode != 400 {
		t.Fatalf("wrong recovery code: %d", r.StatusCode)
	}
	if r, _ := e.vaultToken(t, withCode("dev-2", "8", strings.ToLower(recovery), "0")); r.StatusCode != 200 {
		t.Fatalf("recovery code: %d", r.StatusCode)
	}
	if r, _ := e.vaultToken(t, login(a, a.PasswordHash)); r.StatusCode != 200 {
		t.Fatalf("after recovery, the password alone: %d", r.StatusCode)
	}

	// Set up again, then turn it off from the web app.
	setup = decodeJSONBody[map[string]any](t, e.do(t, "POST", "/api/v1/vault/two-factor/setup", master, nil))
	secret = setup["secret"].(string)
	if r := e.do(t, "POST", "/api/v1/vault/two-factor", body(map[string]string{"code": vaulttest.TOTP(secret, step)}), nil); r.StatusCode != 200 {
		t.Fatalf("enable again: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/v1/vault/two-factor/disable", wrong, nil); r.StatusCode != 403 {
		t.Fatalf("disable with a wrong password: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/v1/vault/two-factor/disable", master, nil); r.StatusCode != 204 {
		t.Fatalf("disable: %d", r.StatusCode)
	}
	if r, _ := e.vaultToken(t, login(a, a.PasswordHash)); r.StatusCode != 200 {
		t.Fatalf("after disabling: %d", r.StatusCode)
	}
}

// multipartUpload builds an attachment upload the way the apps send it.
func multipartUpload(t *testing.T, key, fileName string, data []byte) (string, string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	if key != "" {
		mw.WriteField("key", key)
	}
	fw, err := mw.CreateFormFile("data", fileName)
	if err != nil {
		t.Fatal(err)
	}
	fw.Write(data)
	mw.Close()
	return b.String(), mw.FormDataContentType()
}

// TestVaultAttachments uploads, downloads and deletes attachments, and
// checks they count toward the quota and leave no files behind.
func TestVaultAttachments(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	a := vaulttest.NewAccount("alice@example.com", "correct horse battery staple", vaultIterations)
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	_, tok := e.vaultToken(t, login(a, a.PasswordHash))
	access := tok["access_token"].(string)
	auth := map[string]string{"Authorization": "Bearer " + access}
	_, item := e.vaultJSON(t, "POST", "/api/ciphers", map[string]any{
		"type": 2, "name": vaulttest.EncryptString(a.UserKey, "Passport scan"), "secureNote": map[string]any{"type": 0},
	}, access)
	cid := item["id"].(string)

	// The app encrypts the file with its own key; the server sees ciphertext.
	fileKey := vaulttest.NewKey()
	content := bytes.Repeat([]byte("scan "), 50_000)
	encrypted := []byte(vaulttest.Encrypt(fileKey, content))
	encName := vaulttest.EncryptString(a.UserKey, "passport.pdf")
	encKey := vaulttest.Encrypt(a.UserKey, fileKey.Bytes())

	r, created := e.vaultJSON(t, "POST", "/api/ciphers/"+cid+"/attachment/v2",
		map[string]any{"key": encKey, "fileName": encName, "fileSize": len(encrypted), "adminRequest": false}, access)
	if r.StatusCode != 200 || created["fileUploadType"] != float64(0) || created["object"] != "attachment-fileUpload" ||
		len(created["cipherResponse"].(map[string]any)["attachments"].([]any)) != 1 {
		t.Fatalf("create: %d %v", r.StatusCode, created)
	}
	aid := created["attachmentId"].(string)
	if created["url"] != "/ciphers/"+cid+"/attachment/"+aid {
		t.Fatalf("upload url: %v", created["url"])
	}
	// Not listed until the file is there.
	_, sync := e.vaultJSON(t, "GET", "/api/sync", nil, access)
	if sync["ciphers"].([]any)[0].(map[string]any)["attachments"] != nil {
		t.Fatal("attachment listed before upload")
	}

	// A file of the wrong size is refused.
	body, ctype := multipartUpload(t, "", encName, append(encrypted, make([]byte, 2<<20)...))
	if r := e.do(t, "POST", "/vault/api/ciphers/"+cid+"/attachment/"+aid, body, map[string]string{
		"Authorization": auth["Authorization"], "Content-Type": ctype}); r.StatusCode != 400 {
		t.Fatalf("wrong size: %d", r.StatusCode)
	}
	body, ctype = multipartUpload(t, "", encName, encrypted)
	up := map[string]string{"Authorization": auth["Authorization"], "Content-Type": ctype}
	if r := e.do(t, "POST", "/vault/api/ciphers/"+cid+"/attachment/"+aid, body, up); r.StatusCode != 200 {
		t.Fatalf("upload: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/vault/api/ciphers/"+cid+"/attachment/"+aid, body, up); r.StatusCode != 400 {
		t.Fatalf("second upload: %d", r.StatusCode)
	}

	_, sync = e.vaultJSON(t, "GET", "/api/sync", nil, access)
	atts := sync["ciphers"].([]any)[0].(map[string]any)["attachments"].([]any)
	listed := atts[0].(map[string]any)
	if len(atts) != 1 || listed["id"] != aid || listed["fileName"] != encName || listed["key"] != encKey ||
		listed["size"] != strconv.Itoa(len(encrypted)) || listed["sizeName"] == "" {
		t.Fatalf("listed: %v", atts)
	}

	// Download: a signed link, fetched without the access token.
	_, dl := e.vaultJSON(t, "GET", "/api/ciphers/"+cid+"/attachment/"+aid, nil, access)
	link := dl["url"].(string)
	if !strings.Contains(link, "/vault/attachments/"+cid+"/"+aid+"?token=") {
		t.Fatalf("download link: %v", dl)
	}
	res, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Equal(got, encrypted) {
		t.Fatalf("download: %d, %d bytes", res.StatusCode, len(got))
	}
	plain, err := vaulttest.Decrypt(fileKey, string(got))
	if err != nil || !bytes.Equal(plain, content) {
		t.Fatalf("decrypt download: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(link, "token=", "token=1", 1),
		link[:strings.Index(link, "?")],
		strings.Replace(link, aid, "0123456789abcdef0123", 1),
	} {
		if res, _ := http.Get(bad); res.StatusCode != 404 {
			t.Fatalf("bad link %s: %d", bad, res.StatusCode)
		}
	}

	// Older apps upload the key and file in one request.
	body, ctype = multipartUpload(t, encKey, encName, []byte("2.small|file|mac"))
	r = e.do(t, "POST", "/vault/api/ciphers/"+cid+"/attachment", body, map[string]string{
		"Authorization": auth["Authorization"], "Content-Type": ctype})
	legacy := decodeJSONBody[map[string]any](t, r)
	if r.StatusCode != 200 || len(legacy["attachments"].([]any)) != 2 {
		t.Fatalf("legacy upload: %d %v", r.StatusCode, legacy)
	}

	// Attachments count toward the storage quota.
	usage := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/usage", "", nil))
	if usage["used_bytes"] != float64(len(encrypted)+len("2.small|file|mac")) {
		t.Fatalf("usage: %v", usage)
	}
	e.db.Exec(`UPDATE users SET quota_bytes = ? WHERE username = 'alice'`, len(encrypted)+1000)
	if r, _ := e.vaultJSON(t, "POST", "/api/ciphers/"+cid+"/attachment/v2",
		map[string]any{"key": encKey, "fileName": encName, "fileSize": "5000"}, access); r.StatusCode != 400 {
		t.Fatalf("over quota: %d", r.StatusCode)
	}
	if r, _ := e.vaultJSON(t, "POST", "/api/ciphers/"+cid+"/attachment/v2",
		map[string]any{"key": encKey, "fileName": encName, "fileSize": 600 << 20}, access); r.StatusCode != 413 {
		t.Fatalf("too large: %d", r.StatusCode)
	}

	// Deleting removes the file.
	file := filepath.Join(e.data, "vault", "attachments", cid, aid)
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("file on disk: %v", err)
	}
	r, del := e.vaultJSON(t, "DELETE", "/api/ciphers/"+cid+"/attachment/"+aid, nil, access)
	if r.StatusCode != 200 || len(del["cipher"].(map[string]any)["attachments"].([]any)) != 1 {
		t.Fatalf("delete: %d %v", r.StatusCode, del)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("file left after delete: %v", err)
	}
	if res, _ := http.Get(link); res.StatusCode != 404 {
		t.Fatalf("deleted attachment still downloads: %d", res.StatusCode)
	}

	// Deleting the item for good removes its folder of attachments.
	if r, _ := e.vaultJSON(t, "DELETE", "/api/ciphers/"+cid, nil, access); r.StatusCode != 200 {
		t.Fatalf("delete item: %d", r.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(e.data, "vault", "attachments", cid)); !os.IsNotExist(err) {
		t.Fatalf("attachments left after deleting the item: %v", err)
	}

	// The clean-up removes files without a record (older than an hour).
	orphan := filepath.Join(e.data, "vault", "attachments", "0000aaaa-0000-0000-0000-000000000000", "0123456789abcdef0123")
	os.MkdirAll(filepath.Dir(orphan), 0o700)
	os.WriteFile(orphan, []byte("x"), 0o600)
	old := time.Now().Add(-2 * time.Hour)
	os.Chtimes(orphan, old, old)
	if err := e.vault.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(orphan)); !os.IsNotExist(err) {
		t.Fatalf("orphan left: %v", err)
	}
}
