package httpserver

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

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
