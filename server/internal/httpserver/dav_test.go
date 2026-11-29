package httpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"
)

type davUser struct {
	login, password, id string
}

// newDAVUser creates a user and an app password through the API, as the
// Devices page does, then drops the browser session.
func (e *testEnv) newDAVUser(t *testing.T, name string) davUser {
	t.Helper()
	e.loginAs(t, name)
	resp := e.do(t, "POST", "/api/v1/app-passwords", `{"name":"rclone on nas"}`, nil)
	var created struct {
		Password    string `json:"password"`
		Username    string `json:"username"`
		WebdavURL   string `json:"webdav_url"`
		AppPassword struct {
			ID string `json:"id"`
		} `json:"app_password"`
	}
	json.NewDecoder(resp.Body).Decode(&created)
	if resp.StatusCode != 201 || !strings.HasPrefix(created.Password, "kkp_") || created.Username != name ||
		!strings.HasSuffix(created.WebdavURL, "/dav/") {
		t.Fatalf("create app password: %d %+v", resp.StatusCode, created)
	}
	return davUser{login: name, password: created.Password, id: created.AppPassword.ID}
}

func (e *testEnv) dav(t *testing.T, u davUser, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if u.login != "" {
		req.SetBasicAuth(u.login, u.password)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req) // no cookies
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readBody(r *http.Response) string {
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

func TestDAVAuth(t *testing.T) {
	e := newTestEnv(t)
	u := e.newDAVUser(t, "alice")

	r := e.dav(t, davUser{}, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"})
	if r.StatusCode != 401 || !strings.HasPrefix(r.Header.Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("no credentials: %d %v", r.StatusCode, r.Header)
	}
	if r := e.dav(t, davUser{login: "alice", password: "a very good password"}, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"}); r.StatusCode != 401 {
		t.Fatalf("account password accepted on WebDAV: %d", r.StatusCode)
	}
	if r := e.dav(t, davUser{login: "someoneelse", password: u.password}, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"}); r.StatusCode != 401 {
		t.Fatalf("app password accepted for another username: %d", r.StatusCode)
	}
	for _, login := range []string{"alice", "ALICE", "alice@example.com"} {
		if r := e.dav(t, davUser{login: login, password: u.password}, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"}); r.StatusCode != 207 {
			t.Fatalf("login %q: %d", login, r.StatusCode)
		}
	}
	// App passwords don't work for the API...
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/files?path=/", nil)
	req.SetBasicAuth("alice", u.password)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 401 {
		t.Fatalf("app password accepted by the API: %d", resp.StatusCode)
	}
	// ...and the listing never shows the password again.
	list := e.do(t, "GET", "/api/v1/app-passwords", "", nil)
	if b := readBody(list); strings.Contains(b, "kkp_") || !strings.Contains(b, "rclone on nas") {
		t.Fatalf("list: %s", b)
	}

	if r := e.do(t, "DELETE", "/api/v1/app-passwords/"+u.id, "", nil); r.StatusCode != 204 {
		t.Fatalf("revoke: %d", r.StatusCode)
	}
	if r := e.dav(t, u, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"}); r.StatusCode != 401 {
		t.Fatalf("revoked app password still works: %d", r.StatusCode)
	}
}

func TestDAVOperationsGoThroughTheIndex(t *testing.T) {
	e := newTestEnv(t)
	u := e.newDAVUser(t, "alice")
	cursor := decodeJSONBody[struct{ Cursor int64 }](t, e.do(t, "GET", "/api/v1/sync/snapshot", "", nil)).Cursor

	if r := e.dav(t, u, "MKCOL", "/dav/Docs", "", nil); r.StatusCode != 201 {
		t.Fatalf("mkcol: %d", r.StatusCode)
	}
	if r := e.dav(t, u, "MKCOL", "/dav/Docs", "", nil); r.StatusCode != 405 {
		t.Fatalf("mkcol existing: %d", r.StatusCode)
	}
	r := e.dav(t, u, "PUT", "/dav/Docs/città.txt", "ciao", nil)
	if r.StatusCode != 201 || r.Header.Get("ETag") == "" {
		t.Fatalf("put: %d %v", r.StatusCode, r.Header)
	}
	// Overwrite (WebDAV PUT replaces).
	if r := e.dav(t, u, "PUT", "/dav/Docs/città.txt", "ciao mondo", nil); r.StatusCode != 201 {
		t.Fatalf("overwrite: %d", r.StatusCode)
	}
	n := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/Docs/città.txt", "", nil))
	if n.Version != 2 || n.Size != 10 || !strings.HasPrefix(n.Mime, "text/plain") {
		t.Fatalf("indexed node: %+v", n)
	}

	get := e.dav(t, u, "GET", "/dav/Docs/città.txt", "", nil)
	if b := readBody(get); get.StatusCode != 200 || b != "ciao mondo" ||
		!strings.HasPrefix(get.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(get.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("get: %d %q %v", get.StatusCode, b, get.Header)
	}

	pf := e.dav(t, u, "PROPFIND", "/dav/Docs/", "", map[string]string{"Depth": "1"})
	if b := readBody(pf); pf.StatusCode != 207 || !strings.Contains(b, "citt") || !strings.Contains(b, "getetag") {
		t.Fatalf("propfind: %d %s", pf.StatusCode, b)
	}

	if r := e.dav(t, u, "COPY", "/dav/Docs/città.txt", "", map[string]string{"Destination": e.srv.URL + "/dav/copy.txt"}); r.StatusCode != 201 {
		t.Fatalf("copy: %d", r.StatusCode)
	}
	if r := e.dav(t, u, "MOVE", "/dav/copy.txt", "", map[string]string{"Destination": e.srv.URL + "/dav/Docs/moved.txt"}); r.StatusCode != 201 {
		t.Fatalf("move: %d", r.StatusCode)
	}
	// DELETE goes to the trash.
	if r := e.dav(t, u, "DELETE", "/dav/Docs/moved.txt", "", nil); r.StatusCode != 204 {
		t.Fatalf("delete: %d", r.StatusCode)
	}
	trash := decodeJSONBody[struct{ Items []trashDTO }](t, e.do(t, "GET", "/api/v1/trash", "", nil))
	if len(trash.Items) != 1 || trash.Items[0].OriginalPath != "/Docs/moved.txt" {
		t.Fatalf("trash: %+v", trash.Items)
	}

	// Every change is in the journal that sync clients follow.
	ch := decodeJSONBody[struct{ Changes []changeDTO }](t, e.do(t, "GET", fmt.Sprintf("/api/v1/sync/changes?cursor=%d", cursor), "", nil))
	if len(ch.Changes) != 3 { // Docs, città.txt, moved.txt (deleted)
		t.Fatalf("changes: %+v", ch.Changes)
	}
}

func TestDAVInterruptedPutKeepsTheOldFile(t *testing.T) {
	e := newTestEnv(t)
	u := e.newDAVUser(t, "alice")
	if r := e.dav(t, u, "PUT", "/dav/report.txt", "original content", nil); r.StatusCode != 201 {
		t.Fatalf("put: %d", r.StatusCode)
	}

	// A client sends a header promising 1000 bytes, sends 10, and drops.
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "PUT /dav/report.txt HTTP/1.1\r\nHost: x\r\nAuthorization: Basic %s\r\nContent-Length: 1000\r\n\r\n0123456789",
		basicAuth("alice", u.password))
	time.Sleep(100 * time.Millisecond)
	conn.Close()
	time.Sleep(300 * time.Millisecond)

	get := e.dav(t, u, "GET", "/dav/report.txt", "", nil)
	if b := readBody(get); b != "original content" {
		t.Fatalf("dropped connection replaced the file: %q", b)
	}

	// The body breaks off while the connection stays open (a malformed
	// chunk), so the request isn't cancelled: only the completeness check
	// stops the partial body from being published.
	conn, err = net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "PUT /dav/report.txt HTTP/1.1\r\nHost: x\r\nAuthorization: Basic %s\r\nTransfer-Encoding: chunked\r\n\r\na\r\n0123456789\r\nZZZ\r\n",
		basicAuth("alice", u.password))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	status, _ := bufio.NewReader(conn).ReadString('\n')
	if strings.Contains(status, " 201 ") {
		t.Fatalf("broken chunked body accepted: %q", status)
	}
	get = e.dav(t, u, "GET", "/dav/report.txt", "", nil)
	if b := readBody(get); b != "original content" {
		t.Fatalf("broken body replaced the file: %q", b)
	}
	if n := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/report.txt", "", nil)); n.Version != 1 {
		t.Fatalf("version changed: %d", n.Version)
	}
}

func basicAuth(user, pass string) string {
	req, _ := http.NewRequest("GET", "/", nil)
	req.SetBasicAuth(user, pass)
	return strings.TrimPrefix(req.Header.Get("Authorization"), "Basic ")
}

func TestDAVLimits(t *testing.T) {
	e := newTestEnv(t)
	u := e.newDAVUser(t, "alice")
	var userID string
	e.db.QueryRow(`SELECT id FROM users WHERE username = 'alice'`).Scan(&userID)
	e.db.Exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, userID)

	if r := e.dav(t, u, "PUT", "/dav/a.txt", "12345678", nil); r.StatusCode != 201 {
		t.Fatalf("within quota: %d", r.StatusCode)
	}
	if r := e.dav(t, u, "PUT", "/dav/b.txt", "12345", nil); r.StatusCode != http.StatusInsufficientStorage {
		t.Fatalf("over quota: %d", r.StatusCode)
	}
	if r := e.dav(t, u, "PUT", "/dav/a.txt", "123456789", nil); r.StatusCode != 201 {
		t.Fatalf("replacing counts only the difference: %d", r.StatusCode)
	}
	// Browsers can't be tricked into writing through cached Basic credentials.
	if r := e.dav(t, u, "PUT", "/dav/c.txt", "x", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}); r.StatusCode != 403 {
		t.Fatalf("cross-site put: %d", r.StatusCode)
	}
}

func TestDAVRateLimitsFailures(t *testing.T) {
	e := newTestEnv(t)
	u := e.newDAVUser(t, "alice")
	bad := davUser{login: "alice", password: "kkp_wrong"}
	for i := 0; i < 30; i++ {
		e.dav(t, bad, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"})
	}
	if r := e.dav(t, u, "PROPFIND", "/dav/", "", map[string]string{"Depth": "0"}); r.StatusCode != 429 {
		t.Fatalf("after 30 failures: %d", r.StatusCode)
	}
}

func TestDAVUsersAreIsolated(t *testing.T) {
	e := newTestEnv(t)
	alice := e.newDAVUser(t, "alice")
	e.dav(t, alice, "PUT", "/dav/secret.txt", "s", nil)
	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	bob := e.newDAVUser(t, "bob")
	if r := e.dav(t, bob, "GET", "/dav/secret.txt", "", nil); r.StatusCode != 404 {
		t.Fatalf("bob reads alice's file: %d", r.StatusCode)
	}
	pf := e.dav(t, bob, "PROPFIND", "/dav/", "", map[string]string{"Depth": "1"})
	if strings.Contains(readBody(pf), "secret") {
		t.Fatal("bob's listing shows alice's file")
	}
}

func TestAppPasswordValidation(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	for _, body := range []string{`{"name":""}`, `{"name":"` + strings.Repeat("x", 65) + `"}`} {
		r := e.do(t, "POST", "/api/v1/app-passwords", body, nil)
		if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != "invalid_app_password_name" {
			t.Fatalf("%s: %d %+v", body, r.StatusCode, ae)
		}
	}
	// Device tokens can't create app passwords.
	p := newPKCE()
	_, tok := e.exchange(t, e.approve(t, defaultAuthorize(p)), p)
	if r := e.bearer(t, "GET", "/api/v1/app-passwords", tok.AccessToken); r.StatusCode != 403 {
		t.Fatalf("device listing app passwords: %d", r.StatusCode)
	}
}
