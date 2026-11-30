package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"
)

// public calls a visitor endpoint with no cookies.
func (e *testEnv) public(t *testing.T, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (e *testEnv) mkdirAt(t *testing.T, parent, name string) string {
	t.Helper()
	return decodeJSONBody[nodeDTO](t, e.do(t, "POST", "/api/v1/files/"+parent+"/children", `{"name":"`+name+`","kind":"dir"}`, nil)).ID
}

func (e *testEnv) uploadAt(t *testing.T, parent, name, content string) string {
	t.Helper()
	r := e.tusUpload(t, parent, name, content, 1<<20)
	if r.StatusCode != 204 {
		t.Fatalf("upload %s: %d", name, r.StatusCode)
	}
	return r.Header.Get("Kumokeep-Node-Id")
}

func (e *testEnv) share(t *testing.T, nodeID, body string) shareDTO {
	t.Helper()
	r := e.do(t, "POST", "/api/v1/files/"+nodeID+"/shares", body, nil)
	if r.StatusCode != 201 {
		t.Fatalf("create share: %d %+v", r.StatusCode, decodeError(t, r))
	}
	return decodeJSONBody[shareDTO](t, r)
}

func tokenOf(sh shareDTO) string { return sh.URL[strings.LastIndex(sh.URL, "/")+1:] }

type publicInfo struct {
	PasswordRequired bool           `json:"password_required"`
	Item             *publicNodeDTO `json:"item"`
}

func TestFileShare(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	fid := e.uploadAt(t, root, "report.html", "<script>alert(1)</script>")
	sh := e.share(t, fid, `{}`)
	tok := tokenOf(sh)
	if !strings.Contains(sh.URL, "/s/") || len(tok) != 24 || sh.HasPassword || !sh.Available {
		t.Fatalf("share: %+v", sh)
	}

	r := e.public(t, "GET", "/api/v1/public/shares/"+tok, "", nil)
	info := decodeJSONBody[publicInfo](t, r)
	if r.StatusCode != 200 || info.Item == nil || info.Item.Name != "report.html" || r.Header.Get("X-Robots-Tag") == "" {
		t.Fatalf("info: %d %+v", r.StatusCode, info)
	}
	dl := e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content", "", nil)
	if b := readBody(dl); dl.StatusCode != 200 || b != "<script>alert(1)</script>" ||
		!strings.HasPrefix(dl.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(dl.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("download: %d %v", dl.StatusCode, dl.Header)
	}
	// A file share has nothing "below" it.
	if r := e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content?path=/x", "", nil); r.StatusCode != 404 {
		t.Fatalf("path under a file: %d", r.StatusCode)
	}
	// The public page is served by the web app, marked noindex.
	if r := e.public(t, "GET", "/s/"+tok, "", nil); r.StatusCode != 200 || r.Header.Get("X-Robots-Tag") == "" {
		t.Fatalf("share page: %d %v", r.StatusCode, r.Header)
	}

	list := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil))
	if len(list.Shares) != 1 || list.Shares[0].Downloads != 1 || list.Shares[0].LastAccessedAt == nil || list.Shares[0].Path != "/report.html" {
		t.Fatalf("owner list: %+v", list.Shares)
	}
}

func TestFolderShareStaysInsideTheFolder(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	pub := e.mkdirAt(t, root, "Public")
	sub := e.mkdirAt(t, pub, "Sub")
	e.uploadAt(t, sub, "deep.txt", "deep")
	e.uploadAt(t, pub, "top.txt", "top")
	private := e.mkdirAt(t, root, "Private")
	e.uploadAt(t, private, "secret.txt", "secret")
	e.uploadAt(t, root, "rootfile.txt", "root")
	tok := tokenOf(e.share(t, pub, `{}`))

	ls := decodeJSONBody[struct {
		Folder   publicNodeDTO
		Children []publicNodeDTO
	}](t, e.public(t, "GET", "/api/v1/public/shares/"+tok+"/children", "", nil))
	if ls.Folder.Path != "/" || len(ls.Children) != 2 || ls.Children[0].Name != "Sub" || ls.Children[1].Path != "/top.txt" {
		t.Fatalf("root listing: %+v", ls)
	}
	sublist := decodeJSONBody[struct{ Children []publicNodeDTO }](t, e.public(t, "GET", "/api/v1/public/shares/"+tok+"/children?path=/Sub", "", nil))
	if len(sublist.Children) != 1 || sublist.Children[0].Path != "/Sub/deep.txt" {
		t.Fatalf("sub listing: %+v", sublist)
	}
	if b := readBody(e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content?path="+url.QueryEscape("/Sub/deep.txt"), "", nil)); b != "deep" {
		t.Fatalf("nested download: %q", b)
	}

	for _, p := range []string{"/../Private/secret.txt", "/../rootfile.txt", "/Sub/../../Private/secret.txt", "../rootfile.txt",
		"/Private/secret.txt", "/%2e%2e/rootfile.txt", "/Sub/deep.txt/x"} {
		r := e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content?path="+url.QueryEscape(p), "", nil)
		if body := readBody(r); r.StatusCode != 404 || strings.Contains(body, "secret") || strings.Contains(body, "root") {
			t.Errorf("escape %q: %d %q", p, r.StatusCode, body)
		}
	}
}

func TestPasswordShare(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	fid := e.uploadAt(t, e.rootID(t), "private-name.txt", "hidden")
	sh := e.share(t, fid, `{"password":"open sesame"}`)
	tok := tokenOf(sh)
	if !sh.HasPassword {
		t.Fatal("has_password not set")
	}

	r := e.public(t, "GET", "/api/v1/public/shares/"+tok, "", nil)
	if b := readBody(r); !strings.Contains(b, `"password_required":true`) || strings.Contains(b, "private-name") {
		t.Fatalf("locked info leaks: %s", b)
	}
	if r := e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content", "", nil); r.StatusCode != 401 || decodeError(t, r).Error != "share_password_required" {
		t.Fatalf("locked download: %d", r.StatusCode)
	}
	if r := e.public(t, "POST", "/api/v1/public/shares/"+tok+"/unlock", `{"password":"wrong"}`, nil); r.StatusCode != 403 || decodeError(t, r).Error != "wrong_share_password" {
		t.Fatalf("wrong password: %d", r.StatusCode)
	}
	r = e.public(t, "POST", "/api/v1/public/shares/"+tok+"/unlock", `{"password":"open sesame"}`, nil)
	var un struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	json.NewDecoder(r.Body).Decode(&un)
	if r.StatusCode != 200 || un.AccessToken == "" || un.ExpiresIn != 3600 {
		t.Fatalf("unlock: %d %+v", r.StatusCode, un)
	}
	if b := readBody(e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content?access="+un.AccessToken, "", nil)); b != "hidden" {
		t.Fatalf("download with ?access=: %q", b)
	}
	info := decodeJSONBody[publicInfo](t, e.public(t, "GET", "/api/v1/public/shares/"+tok, "", map[string]string{"Kumokeep-Share-Access": un.AccessToken}))
	if info.Item == nil || info.Item.Name != "private-name.txt" {
		t.Fatalf("unlocked info: %+v", info)
	}

	// Revoking ends both the link and existing access tokens.
	if r := e.do(t, "DELETE", "/api/v1/shares/"+sh.ID, "", nil); r.StatusCode != 204 {
		t.Fatalf("revoke: %d", r.StatusCode)
	}
	if r := e.public(t, "GET", "/api/v1/public/shares/"+tok+"/content?access="+un.AccessToken, "", nil); r.StatusCode != 404 {
		t.Fatalf("revoked link: %d", r.StatusCode)
	}
}

func TestSharePasswordRateLimit(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	tok := tokenOf(e.share(t, e.uploadAt(t, e.rootID(t), "f", "x"), `{"password":"right password"}`))
	for i := 0; i < 10; i++ {
		e.public(t, "POST", "/api/v1/public/shares/"+tok+"/unlock", `{"password":"guess"}`, nil)
	}
	if r := e.public(t, "POST", "/api/v1/public/shares/"+tok+"/unlock", `{"password":"right password"}`, nil); r.StatusCode != 429 {
		t.Fatalf("after 10 wrong passwords: %d", r.StatusCode)
	}
}

func TestShareLifecycle(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	fid := e.uploadAt(t, root, "a.txt", "a")
	sh := e.share(t, fid, `{}`)
	tok := tokenOf(sh)
	status := func() int { return e.public(t, "GET", "/api/v1/public/shares/"+tok, "", nil).StatusCode }

	// Follows renames and moves.
	dir := e.mkdirAt(t, root, "Moved")
	e.do(t, "PATCH", "/api/v1/files/"+fid, `{"name":"b.txt","parent_id":"`+dir+`"}`, nil)
	if s := status(); s != 200 {
		t.Fatalf("after move: %d", s)
	}
	// Paused while in the trash, back after restore.
	e.do(t, "DELETE", "/api/v1/files/"+fid, "", nil)
	if s := status(); s != 404 {
		t.Fatalf("trashed: %d", s)
	}
	list := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil))
	if len(list.Shares) != 1 || list.Shares[0].Available {
		t.Fatalf("trashed share should be listed as unavailable: %+v", list.Shares)
	}
	e.do(t, "POST", "/api/v1/trash/"+fid+"/restore", "", nil)
	if s := status(); s != 200 {
		t.Fatalf("restored: %d", s)
	}
	// Gone with the file.
	e.do(t, "DELETE", "/api/v1/files/"+fid, "", nil)
	e.do(t, "DELETE", "/api/v1/trash/"+fid, "", nil)
	if s := status(); s != 404 {
		t.Fatalf("purged: %d", s)
	}
	list = decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil))
	if len(list.Shares) != 0 {
		t.Fatalf("share outlived its file: %+v", list.Shares)
	}

	// Expiry.
	fid2 := e.uploadAt(t, root, "c.txt", "c")
	soon := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	sh2 := e.share(t, fid2, `{"expires_at":"`+soon+`"}`)
	if sh2.ExpiresAt == nil {
		t.Fatal("expiry not stored")
	}
	e.db.Exec(`UPDATE shares SET expires_at = ? WHERE id = ?`, time.Now().Add(-time.Minute).Unix(), sh2.ID)
	r := e.public(t, "GET", "/api/v1/public/shares/"+tokenOf(sh2), "", nil)
	if ae := decodeError(t, r); r.StatusCode != 410 || ae.Error != "share_expired" {
		t.Fatalf("expired: %d %+v", r.StatusCode, ae)
	}
}

func TestShareValidationAndIsolation(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	fid := e.uploadAt(t, e.rootID(t), "a.txt", "a")
	for body, code := range map[string]string{
		`{"password":"12345"}`: "invalid_share_password",
		`{"expires_at":"` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + `"}`: "invalid_expiry",
	} {
		r := e.do(t, "POST", "/api/v1/files/"+fid+"/shares", body, nil)
		if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != code {
			t.Errorf("%s: %d %+v", body, r.StatusCode, ae)
		}
	}
	sh := e.share(t, fid, `{}`)

	jar, _ := cookiejar.New(nil)
	e.client = &http.Client{Jar: jar}
	e.loginAs(t, "bob")
	if r := e.do(t, "POST", "/api/v1/files/"+fid+"/shares", `{}`, nil); r.StatusCode != 404 {
		t.Fatalf("bob shares alice's file: %d", r.StatusCode)
	}
	if r := e.do(t, "DELETE", "/api/v1/shares/"+sh.ID, "", nil); r.StatusCode != 404 {
		t.Fatalf("bob revokes alice's share: %d", r.StatusCode)
	}
	if l := decodeJSONBody[struct{ Shares []shareDTO }](t, e.do(t, "GET", "/api/v1/shares", "", nil)); len(l.Shares) != 0 {
		t.Fatal("bob sees alice's shares")
	}
}

func TestShareTokenGuessingIsThrottled(t *testing.T) {
	e := newTestEnv(t)
	for i := 0; i < 50; i++ {
		e.public(t, "GET", fmt.Sprintf("/api/v1/public/shares/%024d", i), "", nil)
	}
	if r := e.public(t, "GET", "/api/v1/public/shares/aaaaaaaaaaaaaaaaaaaaaaaa", "", nil); r.StatusCode != 429 {
		t.Fatalf("after 50 misses: %d", r.StatusCode)
	}
}

func TestRedactPath(t *testing.T) {
	for in, want := range map[string]string{
		"/s/abcdefghijklmnopqrstuvwx":                            "/s/…",
		"/api/v1/public/shares/abcdefghijklmnopqrstuvwx/content": "/api/v1/public/shares/…/content",
		"/api/v1/files/123":                                      "/api/v1/files/123",
	} {
		if got := redactPath(in); got != want {
			t.Errorf("redactPath(%q) = %q, want %q", in, got, want)
		}
	}
}
