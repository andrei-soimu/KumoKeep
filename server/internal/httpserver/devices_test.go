package httpserver

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type pkcePair struct{ verifier, challenge string }

func newPKCE() pkcePair {
	b := make([]byte, 32)
	rand.Read(b)
	v := base64.RawURLEncoding.EncodeToString(b) // 43 chars
	sum := sha256.Sum256([]byte(v))
	return pkcePair{verifier: v, challenge: base64.RawURLEncoding.EncodeToString(sum[:])}
}

const loopback = "http://127.0.0.1:53682/callback"

type authorizeBody struct {
	DeviceName          string   `json:"device_name"`
	DeviceKind          string   `json:"device_kind"`
	Scopes              []string `json:"scopes"`
	RedirectURI         string   `json:"redirect_uri"`
	CodeChallenge       string   `json:"code_challenge"`
	CodeChallengeMethod string   `json:"code_challenge_method"`
	State               string   `json:"state"`
	Approve             bool     `json:"approve"`
}

func defaultAuthorize(p pkcePair) authorizeBody {
	return authorizeBody{
		DeviceName: "laptop", DeviceKind: "desktop", Scopes: []string{"files"}, RedirectURI: loopback,
		CodeChallenge: p.challenge, CodeChallengeMethod: "S256", State: "xyz", Approve: true,
	}
}

func (e *testEnv) authorize(t *testing.T, b authorizeBody) *http.Response {
	t.Helper()
	j, _ := json.Marshal(b)
	return e.do(t, "POST", "/api/v1/devices/authorize", string(j), nil)
}

// approve runs the browser half and returns the code from the redirect.
func (e *testEnv) approve(t *testing.T, b authorizeBody) string {
	t.Helper()
	resp := e.authorize(t, b)
	if resp.StatusCode != 200 {
		t.Fatalf("authorize: %d %+v", resp.StatusCode, decodeError(t, resp))
	}
	red := decodeJSONBody[struct {
		RedirectURL string `json:"redirect_url"`
	}](t, resp)
	u, err := url.Parse(red.RedirectURL)
	if err != nil || u.Host != "127.0.0.1:53682" || u.Query().Get("state") != b.State || u.Query().Get("code") == "" {
		t.Fatalf("redirect: %q", red.RedirectURL)
	}
	return u.Query().Get("code")
}

type tokenResp struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type"`
	ExpiresIn    int       `json:"expires_in"`
	Device       deviceDTO `json:"device"`
}

// token calls the token endpoint as the native client would: no cookies.
func (e *testEnv) token(t *testing.T, body map[string]string) (*http.Response, tokenResp) {
	t.Helper()
	j, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/devices/token", strings.NewReader(string(j)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	var tr tokenResp
	if resp.StatusCode == 200 {
		json.NewDecoder(resp.Body).Decode(&tr)
	}
	return resp, tr
}

func (e *testEnv) exchange(t *testing.T, code string, p pkcePair) (*http.Response, tokenResp) {
	return e.token(t, map[string]string{"grant_type": "authorization_code", "code": code, "code_verifier": p.verifier, "redirect_uri": loopback})
}

// bearer makes a request with a device token and no cookies.
func (e *testEnv) bearer(t *testing.T, method, path, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestDeviceLoginFlow(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()

	b := defaultAuthorize(p)
	b.RedirectURI = loopback + "?keep=1" // an existing query must survive
	resp := e.authorize(t, b)
	red := decodeJSONBody[struct {
		RedirectURL string `json:"redirect_url"`
	}](t, resp)
	u, _ := url.Parse(red.RedirectURL)
	if u.Query().Get("keep") != "1" || u.Query().Get("code") == "" {
		t.Fatalf("redirect lost the existing query: %q", red.RedirectURL)
	}

	code := e.approve(t, defaultAuthorize(p))
	r, tok := e.exchange(t, code, p)
	if r.StatusCode != 200 || !strings.HasPrefix(tok.AccessToken, "kka_") || !strings.HasPrefix(tok.RefreshToken, "kkr_") ||
		tok.TokenType != "Bearer" || tok.ExpiresIn != 900 || tok.Device.Name != "laptop" {
		t.Fatalf("exchange: %d %+v", r.StatusCode, tok)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("token response must not be cached")
	}

	// The device can use the files API and /me...
	if r := e.bearer(t, "GET", "/api/v1/files?path=/", tok.AccessToken); r.StatusCode != 200 {
		t.Fatalf("files with bearer: %d", r.StatusCode)
	}
	if r := e.bearer(t, "GET", "/api/v1/me", tok.AccessToken); r.StatusCode != 200 {
		t.Fatalf("me with bearer: %d", r.StatusCode)
	}
	// ...but not manage devices or the account.
	for _, path := range []string{"/api/v1/devices"} {
		if r := e.bearer(t, "GET", path, tok.AccessToken); r.StatusCode != 403 || decodeError(t, r).Error != "insufficient_scope" {
			t.Fatalf("%s with bearer: %d", path, r.StatusCode)
		}
	}
	if r := e.bearer(t, "POST", "/api/v1/devices/authorize", tok.AccessToken); r.StatusCode != 403 {
		t.Fatalf("device approving devices: %d", r.StatusCode)
	}

	devs := decodeJSONBody[struct{ Devices []deviceDTO }](t, e.do(t, "GET", "/api/v1/devices", "", nil))
	if len(devs.Devices) != 1 || devs.Devices[0].ID != tok.Device.ID || devs.Devices[0].Scopes[0] != "files" {
		t.Fatalf("devices: %+v", devs)
	}

	// Revoking from the browser stops the device immediately.
	if r := e.do(t, "DELETE", "/api/v1/devices/"+tok.Device.ID, "", nil); r.StatusCode != 204 {
		t.Fatalf("revoke: %d", r.StatusCode)
	}
	r = e.bearer(t, "GET", "/api/v1/me", tok.AccessToken)
	if r.StatusCode != 401 || !strings.Contains(r.Header.Get("WWW-Authenticate"), "invalid_token") {
		t.Fatalf("revoked access token: %d %v", r.StatusCode, r.Header)
	}
	if r, _ := e.token(t, map[string]string{"grant_type": "refresh_token", "refresh_token": tok.RefreshToken}); r.StatusCode != 400 {
		t.Fatalf("revoked refresh token: %d", r.StatusCode)
	}
}

func TestDeviceCodeIsSingleUseAndBoundToPKCE(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()

	code := e.approve(t, defaultAuthorize(p))
	if r, _ := e.exchange(t, code, p); r.StatusCode != 200 {
		t.Fatalf("first use: %d", r.StatusCode)
	}
	if r, _ := e.exchange(t, code, p); r.StatusCode != 400 {
		t.Fatalf("code reused: %d", r.StatusCode)
	}

	// A wrong verifier burns the code: the right one can't be tried afterwards.
	code = e.approve(t, defaultAuthorize(p))
	other := newPKCE()
	if r, _ := e.exchange(t, code, other); r.StatusCode != 400 {
		t.Fatalf("wrong verifier: %d", r.StatusCode)
	}
	if r, _ := e.exchange(t, code, p); r.StatusCode != 400 {
		t.Fatalf("code usable after a failed attempt: %d", r.StatusCode)
	}

	// The redirect URI must match the approved one.
	code = e.approve(t, defaultAuthorize(p))
	r, _ := e.token(t, map[string]string{"grant_type": "authorization_code", "code": code, "code_verifier": p.verifier,
		"redirect_uri": "http://127.0.0.1:9999/other"})
	if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != "invalid_grant" {
		t.Fatalf("redirect mismatch: %d %+v", r.StatusCode, ae)
	}
	if r, _ := e.token(t, map[string]string{"grant_type": "password"}); r.StatusCode != 400 {
		t.Fatalf("unknown grant: %d", r.StatusCode)
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()
	_, t1 := e.exchange(t, e.approve(t, defaultAuthorize(p)), p)

	r, t2 := e.token(t, map[string]string{"grant_type": "refresh_token", "refresh_token": t1.RefreshToken})
	if r.StatusCode != 200 || t2.RefreshToken == t1.RefreshToken || t2.Device.ID != t1.Device.ID {
		t.Fatalf("refresh: %d %+v", r.StatusCode, t2)
	}
	if r := e.bearer(t, "GET", "/api/v1/me", t2.AccessToken); r.StatusCode != 200 {
		t.Fatalf("new access token: %d", r.StatusCode)
	}

	// Someone replays the old refresh token: the whole device is revoked.
	if r, _ := e.token(t, map[string]string{"grant_type": "refresh_token", "refresh_token": t1.RefreshToken}); r.StatusCode != 400 {
		t.Fatalf("reused refresh token accepted: %d", r.StatusCode)
	}
	if r := e.bearer(t, "GET", "/api/v1/me", t2.AccessToken); r.StatusCode != 401 {
		t.Fatalf("device not revoked after refresh reuse: %d", r.StatusCode)
	}
	if r, _ := e.token(t, map[string]string{"grant_type": "refresh_token", "refresh_token": t2.RefreshToken}); r.StatusCode != 400 {
		t.Fatalf("legit refresh token survived revocation: %d", r.StatusCode)
	}
}

func TestDeviceSignsItselfOut(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()
	_, tok := e.exchange(t, e.approve(t, defaultAuthorize(p)), p)
	if r := e.bearer(t, "DELETE", "/api/v1/devices/current", tok.AccessToken); r.StatusCode != 204 {
		t.Fatalf("sign out: %d", r.StatusCode)
	}
	if r := e.bearer(t, "GET", "/api/v1/me", tok.AccessToken); r.StatusCode != 401 {
		t.Fatalf("after sign out: %d", r.StatusCode)
	}
	if r := e.do(t, "DELETE", "/api/v1/devices/current", "", nil); r.StatusCode != 400 {
		t.Fatalf("browser session on /devices/current: %d", r.StatusCode)
	}
}

func TestAuthorizeRejectsNonLoopbackRedirects(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()
	for _, uri := range []string{
		"https://evil.example/cb",
		"http://evil.example:8080/cb",
		"http://localhost:53682/cb", // resolvable to a non-loopback address
		"http://127.0.0.1/cb",       // no port
		"http://127.0.0.1:53682@evil.example/cb",
		"http://user@127.0.0.1:53682/cb",
		"http://127.0.0.1:53682/cb#frag",
		"http://192.168.1.10:53682/cb",
		"javascript:alert(1)",
		"",
	} {
		for _, approve := range []bool{true, false} { // Deny must not be an open redirect either
			b := defaultAuthorize(p)
			b.RedirectURI, b.Approve = uri, approve
			r := e.authorize(t, b)
			if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != "invalid_redirect_uri" {
				t.Errorf("%q approve=%v: %d %+v", uri, approve, r.StatusCode, ae)
			}
		}
	}
	if b := defaultAuthorize(p); true {
		b.RedirectURI = "http://[::1]:53682/cb"
		if r := e.authorize(t, b); r.StatusCode != 200 {
			t.Errorf("IPv6 loopback rejected: %d", r.StatusCode)
		}
	}
}

func TestAuthorizeValidation(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	p := newPKCE()
	cases := []struct {
		mod  func(*authorizeBody)
		code string
	}{
		{func(b *authorizeBody) { b.CodeChallengeMethod = "plain" }, "invalid_code_challenge"},
		{func(b *authorizeBody) { b.CodeChallenge = "" }, "invalid_code_challenge"},
		{func(b *authorizeBody) { b.CodeChallenge = "too-short" }, "invalid_code_challenge"},
		{func(b *authorizeBody) { b.Scopes = []string{"vault.backup"} }, "invalid_scope"},
		{func(b *authorizeBody) { b.Scopes = []string{"files", "admin"} }, "invalid_scope"},
		{func(b *authorizeBody) { b.DeviceName = "" }, "invalid_device_name"},
		{func(b *authorizeBody) { b.DeviceName = strings.Repeat("x", 65) }, "invalid_device_name"},
		{func(b *authorizeBody) { b.DeviceName = "bad\nname" }, "invalid_device_name"},
		{func(b *authorizeBody) { b.DeviceKind = "toaster" }, "invalid_device_kind"},
	}
	for i, c := range cases {
		b := defaultAuthorize(p)
		c.mod(&b)
		r := e.authorize(t, b)
		if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != c.code {
			t.Errorf("case %d: %d %+v, want %s", i, r.StatusCode, ae, c.code)
		}
	}

	// Scopes are granted as approved: without vault.backup the device lacks it.
	b := defaultAuthorize(p)
	b.Scopes = []string{"vault.backup", "files"}
	_, tok := e.exchange(t, e.approve(t, b), p)
	if strings.Join(tok.Device.Scopes, " ") != "files vault.backup" {
		t.Fatalf("scopes: %v", tok.Device.Scopes)
	}

	// Approval is a state-changing browser request: cross-site posts fail.
	j, _ := json.Marshal(defaultAuthorize(p))
	r := e.do(t, "POST", "/api/v1/devices/authorize", string(j), map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site approve: %d", r.StatusCode)
	}
}

func TestDeviceWithoutFilesScopeIsRefused(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	// Every device gets "files" today; simulate a future device without it.
	p := newPKCE()
	_, tok := e.exchange(t, e.approve(t, defaultAuthorize(p)), p)
	if _, err := e.db.Exec(`UPDATE devices SET scopes = 'vault.backup' WHERE id = ?`, tok.Device.ID); err != nil {
		t.Fatal(err)
	}
	r := e.bearer(t, "GET", "/api/v1/sync/changes?cursor=0", tok.AccessToken)
	if ae := decodeError(t, r); r.StatusCode != 403 || ae.Error != "insufficient_scope" || ae.Params["scope"] != "files" {
		t.Fatalf("missing scope: %d %+v", r.StatusCode, ae)
	}
}
