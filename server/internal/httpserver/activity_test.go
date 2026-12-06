package httpserver

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

type activityPage struct {
	Events []struct {
		ID        int64          `json:"id"`
		Event     string         `json:"event"`
		IP        string         `json:"ip"`
		UserAgent string         `json:"user_agent"`
		Detail    map[string]any `json:"detail"`
		User      *struct {
			Username string `json:"username"`
		} `json:"user"`
	} `json:"events"`
	Next *int64 `json:"next"`
}

func (e *testEnv) activity(t *testing.T, path string) activityPage {
	t.Helper()
	resp := e.do(t, "GET", path, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, readBody(resp))
	}
	return decodeJSONBody[activityPage](t, resp)
}

func (p activityPage) names() string {
	var s []string
	for _, ev := range p.Events {
		name := "-"
		if ev.User != nil {
			name = ev.User.Username
		}
		s = append(s, name+":"+ev.Event)
	}
	return strings.Join(s, " ")
}

func TestActivity(t *testing.T) {
	bob := newTestEnv(t)
	bob.loginAs(t, "bob")
	if _, err := bob.auth.CreateUser(context.Background(), auth.NewUser{
		Username: "alice", Email: "alice@example.com", Password: goodPassword, Role: auth.RoleAdmin,
	}); err != nil {
		t.Fatal(err)
	}
	other := bob.fresh()
	other.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "bob", "password": "wrong password!!"})
	other.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "nobody", "password": "wrong password!!"})
	alice := bob.fresh()
	if code, _ := alice.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "alice", "password": goodPassword}); code != 200 {
		t.Fatalf("alice login: %d", code)
	}

	// Bob sees his own events only, newest first, with the browser recorded.
	mine := bob.activity(t, "/api/v1/account/activity")
	if got := mine.names(); got != "-:login.failed -:login.success" {
		t.Fatalf("bob's activity: %s", got)
	}
	if ev := mine.Events[0]; ev.IP == "" || !strings.HasPrefix(ev.UserAgent, "Go-http-client") {
		t.Errorf("client not recorded: %+v", ev)
	}
	if got := bob.activity(t, "/api/v1/account/activity?category=problems").names(); got != "-:login.failed" {
		t.Errorf("bob's problems: %s", got)
	}
	if resp := bob.do(t, "GET", "/api/v1/admin/activity", "", nil); resp.StatusCode != 403 {
		t.Errorf("admin list as a user: %d", resp.StatusCode)
	}

	// Alice sees everyone's, including sign-ins for unknown usernames.
	all := alice.activity(t, "/api/v1/admin/activity")
	if got := all.names(); got != "alice:login.success -:login.failed bob:login.failed bob:login.success" {
		t.Fatalf("all activity: %s", got)
	}
	if all.Events[1].Detail["login"] != "nobody" {
		t.Errorf("unknown username not kept: %v", all.Events[1].Detail)
	}
	if got := alice.activity(t, "/api/v1/admin/activity?user=BOB").names(); got != "bob:login.failed bob:login.success" {
		t.Errorf("filtered by user: %s", got)
	}
	if got := alice.activity(t, "/api/v1/admin/activity?category=problems").names(); got != "-:login.failed bob:login.failed" {
		t.Errorf("problems: %s", got)
	}

	// Pages: follow next until it runs out.
	var seen []string
	path := "/api/v1/admin/activity?limit=3"
	for {
		p := alice.activity(t, path)
		seen = append(seen, p.names())
		if p.Next == nil {
			break
		}
		path = fmt.Sprintf("/api/v1/admin/activity?limit=3&before=%d", *p.Next)
	}
	if len(seen) != 2 || strings.Join(seen, " ") != all.names() {
		t.Errorf("pages: %q", seen)
	}

	// Refusals after the per-account limit still name the account.
	for range 12 {
		other.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "bob", "password": "wrong password!!"})
	}
	if top := alice.activity(t, "/api/v1/admin/activity?limit=1").Events[0]; top.Event != "login.rate_limited" || top.User == nil || top.User.Username != "bob" {
		t.Errorf("rate-limited sign-in: %+v", top)
	}

	for path, want := range map[string]string{
		"/api/v1/admin/activity?category=nope": "invalid_category",
		"/api/v1/admin/activity?user=nobody":   "unknown_user",
		"/api/v1/admin/activity?before=-1":     "invalid_page",
		"/api/v1/account/activity?limit=x":     "invalid_page",
	} {
		code, res := alice.call(t, "GET", path, nil)
		if code != 400 || res["error"] != want {
			t.Errorf("%s: %d %v, want 400 %s", path, code, res, want)
		}
	}
}
