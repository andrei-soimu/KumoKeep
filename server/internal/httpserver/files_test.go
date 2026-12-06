package httpserver

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

func (e *testEnv) loginAs(t *testing.T, name string) {
	t.Helper()
	if _, err := e.auth.CreateUser(context.Background(), auth.NewUser{
		Username: name, Email: name + "@example.com", Password: "a very good password", Role: auth.RoleUser,
	}); err != nil {
		t.Fatal(err)
	}
	if resp := e.do(t, "POST", "/api/v1/auth/login", `{"login":"`+name+`","password":"a very good password"}`, nil); resp.StatusCode != 200 {
		t.Fatalf("login: %d", resp.StatusCode)
	}
}

func decodeJSONBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decode (status %d): %v", resp.StatusCode, err)
	}
	return v
}

func (e *testEnv) rootID(t *testing.T) string {
	t.Helper()
	return decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/", "", nil)).ID
}

func tusMeta(kv ...string) string {
	var parts []string
	for i := 0; i < len(kv); i += 2 {
		parts = append(parts, kv[i]+" "+base64.StdEncoding.EncodeToString([]byte(kv[i+1])))
	}
	return strings.Join(parts, ",")
}

// tusUpload uploads content in chunks and returns the final PATCH response.
func (e *testEnv) tusUpload(t *testing.T, parent, name, content string, chunk int, extraMeta ...string) *http.Response {
	t.Helper()
	resp := e.do(t, "POST", "/api/v1/uploads", "", map[string]string{
		"Tus-Resumable":   "1.0.0",
		"Upload-Length":   strconv.Itoa(len(content)),
		"Upload-Metadata": tusMeta(append([]string{"parent_id", parent, "name", name}, extraMeta...)...),
	})
	if resp.StatusCode != http.StatusCreated {
		return resp
	}
	loc := resp.Header.Get("Location")
	var last *http.Response
	for off := 0; off < len(content); off += chunk {
		end := min(off+chunk, len(content))
		last = e.do(t, "PATCH", loc, content[off:end], map[string]string{
			"Tus-Resumable": "1.0.0", "Upload-Offset": strconv.Itoa(off), "Content-Type": "application/offset+octet-stream",
		})
		if last.StatusCode != http.StatusNoContent {
			return last
		}
	}
	return last
}

func TestTusUploadAndDownload(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)

	opt := e.do(t, "OPTIONS", "/api/v1/uploads", "", nil)
	if opt.Header.Get("Tus-Version") != "1.0.0" || !strings.Contains(opt.Header.Get("Tus-Extension"), "creation") {
		t.Fatalf("options: %d %v", opt.StatusCode, opt.Header)
	}

	content := "The quick brown fox jumps over the lazy dog"
	sum := sha256.Sum256([]byte(content))
	resp := e.tusUpload(t, root, "fox.txt", content, 10, "sha256", hex.EncodeToString(sum[:]), "mtime_ms", "1700000000000")
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Kumokeep-Node-Id") == "" || resp.Header.Get("Kumokeep-Node-Version") != "1" {
		t.Fatalf("upload: %d %v", resp.StatusCode, resp.Header)
	}
	id := resp.Header.Get("Kumokeep-Node-Id")

	n := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files/"+id, "", nil))
	if n.Path != "/fox.txt" || n.SHA256 != hex.EncodeToString(sum[:]) || n.MtimeMs != 1700000000000 {
		t.Fatalf("node: %+v", n)
	}

	dl := e.do(t, "GET", "/api/v1/files/"+id+"/content", "", nil)
	body, _ := io.ReadAll(dl.Body)
	if dl.StatusCode != 200 || string(body) != content {
		t.Fatalf("download: %d %q", dl.StatusCode, body)
	}
	if !strings.HasPrefix(dl.Header.Get("Content-Disposition"), "attachment") ||
		!strings.Contains(dl.Header.Get("Content-Security-Policy"), "sandbox") ||
		dl.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download headers not safe: %v", dl.Header)
	}
	rng := e.do(t, "GET", "/api/v1/files/"+id+"/content", "", map[string]string{"Range": "bytes=4-8"})
	if b, _ := io.ReadAll(rng.Body); rng.StatusCode != http.StatusPartialContent || string(b) != "quick" {
		t.Fatalf("range: %d %q", rng.StatusCode, b)
	}
}

func TestTusResumeAndOffsetMismatch(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	resp := e.do(t, "POST", "/api/v1/uploads", "", map[string]string{
		"Tus-Resumable": "1.0.0", "Upload-Length": "6", "Upload-Metadata": tusMeta("parent_id", root, "name", "r.bin"),
	})
	loc := resp.Header.Get("Location")
	patch := func(off, body string) *http.Response {
		return e.do(t, "PATCH", loc, body, map[string]string{
			"Tus-Resumable": "1.0.0", "Upload-Offset": off, "Content-Type": "application/offset+octet-stream",
		})
	}
	if r := patch("0", "abc"); r.StatusCode != 204 || r.Header.Get("Upload-Offset") != "3" {
		t.Fatalf("chunk 1: %d %v", r.StatusCode, r.Header)
	}
	head := e.do(t, "HEAD", loc, "", map[string]string{"Tus-Resumable": "1.0.0"})
	if head.Header.Get("Upload-Offset") != "3" || head.Header.Get("Upload-Length") != "6" {
		t.Fatalf("head: %v", head.Header)
	}
	r := patch("1", "xyz")
	if ae := decodeError(t, r); r.StatusCode != 409 || ae.Error != "upload_offset_mismatch" {
		t.Fatalf("mismatch: %d %+v", r.StatusCode, ae)
	}
	if r := patch("3", "def"); r.StatusCode != 204 || r.Header.Get("Kumokeep-Node-Id") == "" {
		t.Fatalf("final chunk: %d", r.StatusCode)
	}
	if r := e.do(t, "HEAD", loc, "", map[string]string{"Tus-Resumable": "1.0.0"}); r.StatusCode != 404 {
		t.Fatalf("finished upload still exists: %d", r.StatusCode)
	}
}

func TestTusProtocolChecks(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)
	if r := e.do(t, "POST", "/api/v1/uploads", "", map[string]string{"Upload-Length": "1", "Upload-Metadata": tusMeta("parent_id", root, "name", "a")}); r.StatusCode != 412 {
		t.Fatalf("missing Tus-Resumable: %d", r.StatusCode)
	}
	r := e.do(t, "POST", "/api/v1/uploads", "", map[string]string{
		"Tus-Resumable": "1.0.0", "Upload-Length": "1", "Upload-Metadata": tusMeta("parent_id", root, "name", "../escape"),
	})
	if ae := decodeError(t, r); r.StatusCode != 400 || ae.Error != "invalid_name" {
		t.Fatalf("path traversal name: %d %+v", r.StatusCode, ae)
	}
	// Uploads are state-changing: cross-site browser requests are refused.
	r = e.do(t, "POST", "/api/v1/uploads", "", map[string]string{
		"Tus-Resumable": "1.0.0", "Upload-Length": "1", "Upload-Metadata": tusMeta("parent_id", root, "name", "a"),
		"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example",
	})
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site upload: %d", r.StatusCode)
	}
}

func TestFilesAPIFlow(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)

	resp := e.do(t, "POST", "/api/v1/files/"+root+"/children", `{"name":"Docs","kind":"dir"}`, nil)
	docs := decodeJSONBody[nodeDTO](t, resp)
	if resp.StatusCode != 201 || docs.Path != "/Docs" || resp.Header.Get("ETag") != `"1"` {
		t.Fatalf("mkdir: %d %+v", resp.StatusCode, docs)
	}
	if r := e.do(t, "POST", "/api/v1/files/"+root+"/children", `{"name":"Docs","kind":"dir"}`, nil); decodeError(t, r).Error != "name_taken" || r.StatusCode != 409 {
		t.Fatalf("duplicate: %d", r.StatusCode)
	}

	up := e.tusUpload(t, docs.ID, "a.txt", "hello", 100)
	fid := up.Header.Get("Kumokeep-Node-Id")

	// Rename with a stale If-Match is a conflict carrying the current version.
	r := e.do(t, "PATCH", "/api/v1/files/"+fid, `{"name":"b.txt"}`, map[string]string{"If-Match": `"7"`})
	if ae := decodeError(t, r); r.StatusCode != 409 || ae.Error != "version_conflict" || ae.Params["current_version"] != float64(1) {
		t.Fatalf("stale rename: %d %+v", r.StatusCode, ae)
	}
	r = e.do(t, "PATCH", "/api/v1/files/"+fid, `{"name":"b.txt","parent_id":"`+root+`"}`, map[string]string{"If-Match": `"1"`})
	if moved := decodeJSONBody[nodeDTO](t, r); r.StatusCode != 200 || moved.Path != "/b.txt" || moved.Version != 2 {
		t.Fatalf("move: %d %+v", r.StatusCode, moved)
	}

	kids := decodeJSONBody[struct{ Children []nodeDTO }](t, e.do(t, "GET", "/api/v1/files/"+root+"/children", "", nil))
	if len(kids.Children) != 2 || kids.Children[0].Name != "Docs" {
		t.Fatalf("children: %+v", kids)
	}

	if r := e.do(t, "DELETE", "/api/v1/files/"+fid, "", nil); r.StatusCode != 204 {
		t.Fatalf("trash: %d", r.StatusCode)
	}
	if r := e.do(t, "GET", "/api/v1/files/"+fid, "", nil); r.StatusCode != 404 {
		t.Fatalf("trashed still visible: %d", r.StatusCode)
	}
	trash := decodeJSONBody[struct{ Items []trashDTO }](t, e.do(t, "GET", "/api/v1/trash", "", nil))
	if len(trash.Items) != 1 || trash.Items[0].OriginalPath != "/b.txt" {
		t.Fatalf("trash: %+v", trash)
	}
	if r := e.do(t, "POST", "/api/v1/trash/"+fid+"/restore", "", nil); r.StatusCode != 200 {
		t.Fatalf("restore: %d", r.StatusCode)
	}
	usage := decodeJSONBody[map[string]any](t, e.do(t, "GET", "/api/v1/usage", "", nil))
	if usage["used_bytes"] != float64(5) || usage["quota_bytes"] != nil {
		t.Fatalf("usage: %v", usage)
	}

	// Emptying the trash deletes what's in it, nothing else.
	if r := e.do(t, "DELETE", "/api/v1/files/"+fid, "", nil); r.StatusCode != 204 {
		t.Fatalf("trash again: %d", r.StatusCode)
	}
	r = e.do(t, "DELETE", "/api/v1/trash", "", nil)
	if got := decodeJSONBody[map[string]int](t, r); r.StatusCode != 200 || got["deleted"] != 1 {
		t.Fatalf("empty trash: %d %v", r.StatusCode, got)
	}
	trash = decodeJSONBody[struct{ Items []trashDTO }](t, e.do(t, "GET", "/api/v1/trash", "", nil))
	kids = decodeJSONBody[struct{ Children []nodeDTO }](t, e.do(t, "GET", "/api/v1/files/"+root+"/children", "", nil))
	if len(trash.Items) != 0 || len(kids.Children) != 1 || kids.Children[0].Name != "Docs" {
		t.Fatalf("after emptying: trash %+v, root %+v", trash, kids)
	}
}

func TestSyncSnapshotChangesAndEvents(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	root := e.rootID(t)

	snap := decodeJSONBody[struct {
		Nodes  []nodeDTO
		Cursor int64
	}](t, e.do(t, "GET", "/api/v1/sync/snapshot?path=/", "", nil))
	if len(snap.Nodes) != 1 || snap.Nodes[0].ID != root {
		t.Fatalf("snapshot: %+v", snap)
	}

	// Open the event stream before making a change.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+"/api/v1/sync/events", nil)
	stream, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if ct := stream.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	lines := bufio.NewScanner(stream.Body)
	next := func() string {
		for lines.Scan() {
			if l := lines.Text(); strings.HasPrefix(l, "event: ") {
				lines.Scan()
				return l + " " + lines.Text()
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return ""
	}
	if ev := next(); !strings.HasPrefix(ev, "event: ready") {
		t.Fatalf("first event %q", ev)
	}

	e.do(t, "POST", "/api/v1/files/"+root+"/children", `{"name":"New","kind":"dir"}`, nil)
	if ev := next(); !strings.HasPrefix(ev, "event: change data: {\"cursor\":") {
		t.Fatalf("change event %q", ev)
	}

	ch := decodeJSONBody[struct {
		Changes []changeDTO
		Cursor  int64
		HasMore bool `json:"has_more"`
	}](t, e.do(t, "GET", "/api/v1/sync/changes?cursor="+strconv.FormatInt(snap.Cursor, 10), "", nil))
	if len(ch.Changes) != 1 || ch.Changes[0].Node == nil || ch.Changes[0].Node.Path != "/New" || ch.Cursor <= snap.Cursor {
		t.Fatalf("changes: %+v", ch)
	}
	if r := e.do(t, "GET", "/api/v1/sync/changes?cursor=-1", "", nil); decodeError(t, r).Error != "invalid_cursor" {
		t.Fatal("negative cursor accepted")
	}

	// After pruning past a cursor, it gets 410 and the client re-snapshots.
	e.db.Exec(`UPDATE users SET journal_floor = ?`, ch.Cursor)
	r := e.do(t, "GET", "/api/v1/sync/changes?cursor="+strconv.FormatInt(snap.Cursor, 10), "", nil)
	if r.StatusCode != http.StatusGone || decodeError(t, r).Error != "cursor_expired" {
		t.Fatalf("expired cursor: %d", r.StatusCode)
	}
	if r := e.do(t, "GET", "/api/v1/sync/changes?cursor="+strconv.FormatInt(ch.Cursor, 10), "", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("cursor at the floor: %d", r.StatusCode)
	}
}

func TestFilesRequireLogin(t *testing.T) {
	e := newTestEnv(t)
	for _, p := range []string{"/api/v1/files?path=/", "/api/v1/sync/changes", "/api/v1/trash", "/api/v1/usage"} {
		if r := e.do(t, "GET", p, "", nil); r.StatusCode != 401 {
			t.Errorf("%s without login: %d", p, r.StatusCode)
		}
	}
}
