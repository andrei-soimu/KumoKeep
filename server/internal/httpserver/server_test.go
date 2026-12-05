package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/config"
	"github.com/andrei-soimu/KumoKeep/server/internal/db"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/jobs"
	"github.com/andrei-soimu/KumoKeep/server/internal/notes"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
)

type testEnv struct {
	db     *sql.DB
	srv    *httptest.Server
	client *http.Client
	auth   *auth.Service
	jobs   *jobs.Queue
	photos *photos.Service
	vault  *vault.Service
	data   string // the data directory (photos cache, vault attachments)
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authSvc := auth.NewService(database, log)
	filesSvc := files.NewService(database, t.TempDir(), log)

	cfg := &config.Config{}
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	cfg.BaseURL, _ = url.Parse(srv.URL)
	dataDir := t.TempDir()
	vaultSvc, err := vault.NewService(context.Background(), database, cfg.BaseURL, dataDir, log)
	if err != nil {
		t.Fatal(err)
	}
	queue := jobs.New(database, log)
	photosSvc := photos.NewService(database, filesSvc, queue, photos.FindTools(), dataDir, log)
	srv.Config.Handler = New(cfg, authSvc, filesSvc, notes.NewService(database, filesSvc, log), photosSvc, vaultSvc, log).Handler()

	jar, _ := cookiejar.New(nil)
	return &testEnv{db: database, srv: srv, client: &http.Client{Jar: jar}, auth: authSvc, jobs: queue, photos: photosSvc,
		vault: vaultSvc, data: dataDir}
}

func (e *testEnv) do(t *testing.T, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestHealthAndHeaders(t *testing.T) {
	e := newTestEnv(t)
	resp := e.do(t, "GET", "/api/v1/health", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for k, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestLoginMeLogout(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.auth.CreateUser(context.Background(), auth.NewUser{
		Username: "alice", Email: "alice@example.com", Password: "a very good password", Role: auth.RoleAdmin,
	})
	if err != nil {
		t.Fatal(err)
	}

	if resp := e.do(t, "GET", "/api/v1/me", "", nil); resp.StatusCode != 401 {
		t.Fatalf("me before login: %d", resp.StatusCode)
	}
	if resp := e.do(t, "POST", "/api/v1/auth/login", `{"login":"alice","password":"nope nope nope"}`, nil); resp.StatusCode != 401 {
		t.Fatalf("bad login: %d", resp.StatusCode)
	}
	resp := e.do(t, "POST", "/api/v1/auth/login", `{"login":"alice","password":"a very good password"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	if c := resp.Cookies(); len(c) != 1 || !c[0].HttpOnly {
		t.Fatalf("session cookie missing or not HttpOnly: %+v", c)
	}

	resp = e.do(t, "GET", "/api/v1/me", "", nil)
	var me userDTO
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil || me.Username != "alice" {
		t.Fatalf("me: %d %+v %v", resp.StatusCode, me, err)
	}

	if resp := e.do(t, "POST", "/api/v1/auth/logout", "", nil); resp.StatusCode != 204 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if resp := e.do(t, "GET", "/api/v1/me", "", nil); resp.StatusCode != 401 {
		t.Fatalf("me after logout: %d", resp.StatusCode)
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	e := newTestEnv(t)
	resp := e.do(t, "POST", "/api/v1/auth/login", `{"login":"a","password":"b"}`,
		map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST: %d, want 403", resp.StatusCode)
	}
}

func TestLoginRequiresJSON(t *testing.T) {
	e := newTestEnv(t)
	resp := e.do(t, "POST", "/api/v1/auth/login", "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", resp.StatusCode)
	}
}

func TestLoginRateLimitPerAccount(t *testing.T) {
	e := newTestEnv(t)
	body := `{"login":"victim","password":"wrong password!"}`
	for i := 0; i < 5; i++ {
		if resp := e.do(t, "POST", "/api/v1/auth/login", body, nil); resp.StatusCode != 401 {
			t.Fatalf("attempt %d: %d", i, resp.StatusCode)
		}
	}
	if resp := e.do(t, "POST", "/api/v1/auth/login", body, nil); resp.StatusCode != 429 {
		t.Fatalf("6th attempt: %d, want 429", resp.StatusCode)
	}
}

func TestAdminOnlyInvites(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	for _, u := range []auth.NewUser{
		{Username: "admin", Email: "admin@example.com", Password: "a very good password", Role: auth.RoleAdmin},
		{Username: "user", Email: "user@example.com", Password: "a very good password", Role: auth.RoleUser},
	} {
		if _, err := e.auth.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}

	e.do(t, "POST", "/api/v1/auth/login", `{"login":"user","password":"a very good password"}`, nil)
	if resp := e.do(t, "POST", "/api/v1/admin/invites", `{}`, nil); resp.StatusCode != 403 {
		t.Fatalf("user creating invite: %d", resp.StatusCode)
	}

	e.do(t, "POST", "/api/v1/auth/login", `{"login":"admin","password":"a very good password"}`, nil)
	resp := e.do(t, "POST", "/api/v1/admin/invites", `{"email":"new@example.com"}`, nil)
	if resp.StatusCode != 201 {
		t.Fatalf("admin creating invite: %d", resp.StatusCode)
	}
	var inv struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&inv)

	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	resp = e.do(t, "POST", "/api/v1/auth/register",
		`{"invite":"`+inv.Token+`","username":"newbie","email":"new@example.com","password":"a very good password"}`, nil)
	if resp.StatusCode != 201 {
		t.Fatalf("register: %d", resp.StatusCode)
	}
	if resp := e.do(t, "GET", "/api/v1/me", "", nil); resp.StatusCode != 200 {
		t.Fatalf("me after register: %d", resp.StatusCode)
	}
}

// registerInvite logs in as a fresh admin and returns a new invite token.
func (e *testEnv) registerInvite(t *testing.T) string {
	t.Helper()
	if _, err := e.auth.CreateUser(context.Background(), auth.NewUser{
		Username: "admin", Email: "admin@example.com", Password: "a very good password", Role: auth.RoleAdmin,
	}); err != nil {
		t.Fatal(err)
	}
	e.do(t, "POST", "/api/v1/auth/login", `{"login":"admin","password":"a very good password"}`, nil)
	resp := e.do(t, "POST", "/api/v1/admin/invites", `{}`, nil)
	var inv struct{ Token string }
	json.NewDecoder(resp.Body).Decode(&inv)
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	return inv.Token
}

func decodeError(t *testing.T, resp *http.Response) apiError {
	t.Helper()
	var ae apiError
	if err := json.NewDecoder(resp.Body).Decode(&ae); err != nil {
		t.Fatal(err)
	}
	return ae
}

func TestRegisterErrorCodes(t *testing.T) {
	e := newTestEnv(t)
	inv := e.registerInvite(t)

	resp := e.do(t, "POST", "/api/v1/auth/register",
		`{"invite":"`+inv+`","username":"newbie","email":"new@example.com","password":"short"}`, nil)
	ae := decodeError(t, resp)
	if resp.StatusCode != 400 || ae.Error != "password_too_short" || ae.Field != "password" || ae.Params["min"] != float64(12) {
		t.Fatalf("short password: %d %+v", resp.StatusCode, ae)
	}

	resp = e.do(t, "POST", "/api/v1/auth/register",
		`{"invite":"`+inv+`","username":"admin","email":"new@example.com","password":"a very good password"}`, nil)
	if ae := decodeError(t, resp); resp.StatusCode != 409 || ae.Error != "username_taken" || ae.Field != "username" {
		t.Fatalf("taken username: %d %+v", resp.StatusCode, ae)
	}

	resp = e.do(t, "POST", "/api/v1/auth/register",
		`{"invite":"`+inv+`","username":"newbie","email":"new@example.com","password":"a very good password","locale":"de"}`, nil)
	if ae := decodeError(t, resp); resp.StatusCode != 400 || ae.Error != "invalid_locale" {
		t.Fatalf("bad locale: %d %+v", resp.StatusCode, ae)
	}
}

func TestRegisterLocaleFromAcceptLanguage(t *testing.T) {
	e := newTestEnv(t)
	inv := e.registerInvite(t)
	resp := e.do(t, "POST", "/api/v1/auth/register",
		`{"invite":"`+inv+`","username":"marco","email":"marco@example.com","password":"a very good password"}`,
		map[string]string{"Accept-Language": "it-IT,it;q=0.9,en;q=0.5"})
	var u userDTO
	json.NewDecoder(resp.Body).Decode(&u)
	if resp.StatusCode != 201 || u.Locale != "it" {
		t.Fatalf("register: %d locale=%q", resp.StatusCode, u.Locale)
	}
}

func TestUpdateMeLocale(t *testing.T) {
	e := newTestEnv(t)
	e.registerInvite(t) // creates admin
	e.do(t, "POST", "/api/v1/auth/login", `{"login":"admin","password":"a very good password"}`, nil)

	resp := e.do(t, "PATCH", "/api/v1/me", `{"locale":"it"}`, nil)
	var u userDTO
	json.NewDecoder(resp.Body).Decode(&u)
	if resp.StatusCode != 200 || u.Locale != "it" {
		t.Fatalf("patch: %d %q", resp.StatusCode, u.Locale)
	}
	resp = e.do(t, "GET", "/api/v1/me", "", nil)
	json.NewDecoder(resp.Body).Decode(&u)
	if u.Locale != "it" {
		t.Fatalf("not persisted: %q", u.Locale)
	}
	resp = e.do(t, "PATCH", "/api/v1/me", `{"locale":"klingon"}`, nil)
	if ae := decodeError(t, resp); resp.StatusCode != 400 || ae.Error != "invalid_locale" || ae.Field != "locale" {
		t.Fatalf("invalid: %d %+v", resp.StatusCode, ae)
	}
}

func TestRateLimitedHasRetryParam(t *testing.T) {
	e := newTestEnv(t)
	body := `{"login":"victim","password":"wrong password!"}`
	for i := 0; i < 5; i++ {
		e.do(t, "POST", "/api/v1/auth/login", body, nil)
	}
	resp := e.do(t, "POST", "/api/v1/auth/login", body, nil)
	ae := decodeError(t, resp)
	if resp.StatusCode != 429 || ae.Params["retry_after_seconds"] != float64(900) || resp.Header.Get("Retry-After") != "900" {
		t.Fatalf("rate limited: %d %+v", resp.StatusCode, ae)
	}
}
