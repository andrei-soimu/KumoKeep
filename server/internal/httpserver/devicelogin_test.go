package httpserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/totp"
)

// appLogin signs in as the mobile app would: JSON, no cookies.
func (e *testEnv) appLogin(t *testing.T, path string, body any) (int, map[string]any, *http.Response) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, resp
}

func appSignIn(login, password string) map[string]any {
	return map[string]any{"login": login, "password": password, "device_name": "Pixel 9", "device_kind": "mobile"}
}

func TestAppSignInWithPassword(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")

	// Wrong password, bad device details.
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login", appSignIn("alice", "wrong wrong wrong")); c != 401 || res["error"] != "invalid_credentials" {
		t.Fatalf("wrong password: %d %v", c, res)
	}
	bad := appSignIn("alice", goodPassword)
	bad["device_name"] = " "
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login", bad); c != 400 || res["error"] != "invalid_device_name" {
		t.Fatalf("empty name: %d %v", c, res)
	}
	bad = appSignIn("alice", goodPassword)
	bad["device_kind"] = "desktop" // desktops are approved in the browser
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login", bad); c != 400 || res["error"] != "invalid_device_kind" {
		t.Fatalf("desktop kind: %d %v", c, res)
	}

	// The right password gives device tokens for files only, and no cookie.
	c, res, resp := e.appLogin(t, "/api/v1/devices/login", appSignIn("ALICE@example.com", goodPassword))
	if c != 200 || !strings.HasPrefix(res["access_token"].(string), "kka_") || !strings.HasPrefix(res["refresh_token"].(string), "kkr_") {
		t.Fatalf("sign in: %d %v", c, res)
	}
	if len(resp.Cookies()) != 0 {
		t.Fatalf("cookies: %v", resp.Cookies())
	}
	dev := res["device"].(map[string]any)
	if dev["name"] != "Pixel 9" || dev["kind"] != "mobile" || len(dev["scopes"].([]any)) != 1 || dev["scopes"].([]any)[0] != "files" {
		t.Fatalf("device: %v", dev)
	}
	access := res["access_token"].(string)
	if r := e.bearer(t, "GET", "/api/v1/usage", access); r.StatusCode != 200 {
		t.Fatalf("files with the token: %d", r.StatusCode)
	}
	if r := e.bearer(t, "GET", "/api/v1/vault/backup", access); r.StatusCode != 403 {
		t.Fatalf("vault backup with the token: %d", r.StatusCode)
	}
	// It refreshes like any device, and shows on the Devices page.
	if r, tr := e.token(t, map[string]string{"grant_type": "refresh_token", "refresh_token": res["refresh_token"].(string)}); r.StatusCode != 200 || tr.Device.ID != dev["id"] {
		t.Fatalf("refresh: %d", r.StatusCode)
	}
	if _, list := e.call(t, "GET", "/api/v1/devices", nil); len(list["devices"].([]any)) != 1 {
		t.Fatalf("devices: %v", list)
	}
	var n int
	e.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE event = 'login.success' AND json_extract(detail, '$.device') = 'Pixel 9'`).Scan(&n)
	if n != 1 {
		t.Fatalf("audit login.success: %d", n)
	}
}

func TestAppSignInWithTwoStep(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	_, setup := e.call(t, "POST", "/api/v1/account/two-step/totp/setup", map[string]any{"password": goodPassword})
	secret, _ := totp.B32.DecodeString(setup["secret"].(string))
	step := time.Now().Unix() / totp.Period
	_, on := e.call(t, "POST", "/api/v1/account/two-step/totp", map[string]any{"code": totp.Code(secret, step)})
	recovery := codes(t, on)
	// A passkey too: the app can't answer one, so it isn't offered.
	if _, err := e.db.Exec(`INSERT INTO passkeys (id, user_id, credential_id, name, credential, created_at)
		SELECT 'pk1', id, x'01', 'Laptop', '{}', 0 FROM users WHERE username = 'alice'`); err != nil {
		t.Fatal(err)
	}

	start := func() string {
		t.Helper()
		c, res, _ := e.appLogin(t, "/api/v1/devices/login", appSignIn("alice", goodPassword))
		second, ok := res["second_step"].(map[string]any)
		if c != 200 || !ok || res["access_token"] != nil {
			t.Fatalf("password: %d %v", c, res)
		}
		m := second["methods"].([]any)
		if len(m) != 2 || m[0] != "totp" || m[1] != "recovery_code" {
			t.Fatalf("methods: %v", m)
		}
		return second["token"].(string)
	}

	// A pending app sign-in can't become a web session, nor the other way.
	token := start()
	if c, res := e.fresh().call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": totp.Code(secret, step+1)}); c != 401 || res["error"] != "login_expired" {
		t.Fatalf("app sign-in finished on the web: %d %v", c, res)
	}
	webToken, _ := e.fresh().password(t, "alice")
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login/second-step", map[string]any{"token": webToken, "method": "totp", "code": totp.Code(secret, step+1)}); c != 401 || res["error"] != "login_expired" {
		t.Fatalf("web sign-in finished by the app: %d %v", c, res)
	}

	// Wrong code, then the right one.
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login/second-step", map[string]any{"token": token, "method": "totp", "code": "000000"}); c != 401 || res["error"] != "wrong_two_step_code" {
		t.Fatalf("wrong code: %d %v", c, res)
	}
	c, res, _ := e.appLogin(t, "/api/v1/devices/login/second-step", map[string]any{"token": token, "method": "totp", "code": totp.Code(secret, step+1)})
	if c != 200 || res["device"].(map[string]any)["name"] != "Pixel 9" {
		t.Fatalf("second step: %d %v", c, res)
	}
	if r := e.bearer(t, "GET", "/api/v1/usage", res["access_token"].(string)); r.StatusCode != 200 {
		t.Fatalf("files with the token: %d", r.StatusCode)
	}
	// Used once.
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login/second-step", map[string]any{"token": token, "method": "recovery_code", "code": recovery[0]}); c != 401 || res["error"] != "login_expired" {
		t.Fatalf("used token: %d %v", c, res)
	}

	// A recovery code works too.
	token = start()
	if c, res, _ := e.appLogin(t, "/api/v1/devices/login/second-step", map[string]any{"token": token, "method": "recovery_code", "code": recovery[0]}); c != 200 {
		t.Fatalf("recovery code: %d %v", c, res)
	}
	if _, list := e.call(t, "GET", "/api/v1/devices", nil); len(list["devices"].([]any)) != 2 {
		t.Fatalf("devices: %v", list)
	}
}
