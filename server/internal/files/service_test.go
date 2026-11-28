package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/db"
)

type env struct {
	t       *testing.T
	s       *Service
	db      *sql.DB
	dataDir string
}

var ctx = context.Background()

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &env{t: t, s: NewService(database, dir, log), db: database, dataDir: dir}
}

func (e *env) user(name string) string {
	e.t.Helper()
	a := auth.NewService(e.db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	u, err := a.CreateUser(ctx, auth.NewUser{Username: name, Email: name + "@example.com", Password: "a very good password", Role: auth.RoleUser})
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

func (e *env) root(user string) Node {
	e.t.Helper()
	r, err := e.s.Root(ctx, user)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) mkdir(user, parent, name string) Node {
	e.t.Helper()
	n, err := e.s.Mkdir(ctx, user, parent, name)
	if err != nil {
		e.t.Fatalf("mkdir %q: %v", name, err)
	}
	return n
}

// upload sends content in one piece and returns the node.
func (e *env) upload(user, parent, name, content string, baseVersion int64) (*Node, error) {
	up, n, err := e.s.CreateUpload(ctx, user, UploadRequest{ParentID: parent, Name: name, Length: int64(len(content)), BaseVersion: baseVersion})
	if err != nil || n != nil {
		return n, err
	}
	_, n, err = e.s.WriteUpload(ctx, user, up.ID, 0, strings.NewReader(content))
	return n, err
}

func (e *env) mustUpload(user, parent, name, content string, baseVersion int64) *Node {
	e.t.Helper()
	n, err := e.upload(user, parent, name, content, baseVersion)
	if err != nil {
		e.t.Fatalf("upload %q: %v", name, err)
	}
	return n
}

func (e *env) disk(user, rel string) string {
	return filepath.Join(e.dataDir, "users", user, rel)
}

func wantCode(t *testing.T, err error, code string) *apperr.Error {
	t.Helper()
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("got error %v, want code %q", err, code)
	}
	return ae
}

func TestMkdirResolveChildren(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	if root.Path != "/" || !root.IsDir() {
		t.Fatalf("root: %+v", root)
	}
	photos := e.mkdir(u, root.ID, "Photos")
	y := e.mkdir(u, photos.ID, "2026")
	e.mustUpload(u, root.ID, "a.txt", "x", 0)

	got, err := e.s.Resolve(ctx, u, "/Photos/2026")
	if err != nil || got.ID != y.ID || got.Path != "/Photos/2026" {
		t.Fatalf("resolve: %+v %v", got, err)
	}
	if _, err := os.Stat(e.disk(u, "files/Photos/2026")); err != nil {
		t.Fatalf("folder not on disk: %v", err)
	}
	kids, err := e.s.Children(ctx, u, root.ID)
	if err != nil || len(kids) != 2 || kids[0].Name != "Photos" || kids[1].Name != "a.txt" {
		t.Fatalf("children (folders first): %+v %v", kids, err)
	}
}

func TestInvalidNames(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	for _, name := range []string{"", " ", ".", "..", "a/b", `a\b`, "../etc", "nul\x00", "tab\tname", strings.Repeat("a", 256), "\xff\xfe"} {
		if _, err := e.s.Mkdir(ctx, u, root.ID, name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("mkdir %q: %v, want invalid_name", name, err)
		}
	}
	for _, p := range []string{"/../etc", "/a/../../b"} {
		if _, err := e.s.Resolve(ctx, u, p); !errors.Is(err, ErrInvalidName) {
			t.Errorf("resolve %q: %v", p, err)
		}
	}
	// NFD input (macOS) and NFC input name the same folder.
	n := e.mkdir(u, root.ID, "café")
	if n.Name != "café" {
		t.Fatalf("not normalised to NFC: %q", n.Name)
	}
	if _, err := e.s.Mkdir(ctx, u, root.ID, "café"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("NFC duplicate: %v", err)
	}
}

func TestNameTakenIncludesUntrackedFiles(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	e.mkdir(u, root.ID, "Docs")
	if _, err := e.s.Mkdir(ctx, u, root.ID, "Docs"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	// A file put on disk outside KumoKeep must never be overwritten.
	if err := os.WriteFile(e.disk(u, "files/stray.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Mkdir(ctx, u, root.ID, "stray.txt"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("mkdir over untracked file: %v", err)
	}
	if _, err := e.upload(u, root.ID, "stray.txt", "theirs", 0); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("upload over untracked file: %v", err)
	}
	if b, _ := os.ReadFile(e.disk(u, "files/stray.txt")); string(b) != "mine" {
		t.Fatalf("untracked file was overwritten: %q", b)
	}
}

func TestUploadCreateReplaceAndConflicts(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)

	n := e.mustUpload(u, root.ID, "notes.txt", "hello", 0)
	sum := sha256.Sum256([]byte("hello"))
	if n.Version != 1 || n.Size != 5 || !bytes.Equal(n.Sha256, sum[:]) || !strings.HasPrefix(n.Mime, "text/plain") {
		t.Fatalf("created: %+v", n.Node)
	}
	if b, _ := os.ReadFile(e.disk(u, "files/notes.txt")); string(b) != "hello" {
		t.Fatalf("disk content %q", b)
	}

	// Creating again without knowing the existing version is a conflict.
	_, err := e.upload(u, root.ID, "notes.txt", "other", 0)
	if ae := wantCode(t, err, "version_conflict"); ae.Params["current_version"] != int64(1) {
		t.Fatalf("params: %v", ae.Params)
	}
	// Replacing with the right base version works.
	n2 := e.mustUpload(u, root.ID, "notes.txt", "hello, world", 1)
	if n2.ID != n.ID || n2.Version != 2 || n2.Size != 12 {
		t.Fatalf("replaced: %+v", n2.Node)
	}
	// A stale base version is rejected and the content stays.
	_, err = e.upload(u, root.ID, "notes.txt", "stale", 1)
	if ae := wantCode(t, err, "version_conflict"); ae.Params["current_version"] != int64(2) {
		t.Fatalf("params: %v", ae.Params)
	}
	if b, _ := os.ReadFile(e.disk(u, "files/notes.txt")); string(b) != "hello, world" {
		t.Fatalf("content changed by rejected upload: %q", b)
	}
	// Replacing a file that was deleted meanwhile is a conflict too.
	if err := e.s.Trash(ctx, u, n.ID, 0); err != nil {
		t.Fatal(err)
	}
	_, err = e.upload(u, root.ID, "notes.txt", "x", 2)
	wantCode(t, err, "version_conflict")
	// Uploading over a folder is a name clash.
	e.mkdir(u, root.ID, "dir")
	_, err = e.upload(u, root.ID, "dir", "x", 0)
	wantCode(t, err, "name_taken")
}

func TestEmptyUploadCompletesImmediately(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	_, n, err := e.s.CreateUpload(ctx, u, UploadRequest{ParentID: e.root(u).ID, Name: "empty", Length: 0})
	if err != nil || n == nil || n.Size != 0 {
		t.Fatalf("empty upload: %+v %v", n, err)
	}
}

func TestResumableUpload(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	content := "0123456789"
	sum := sha256.Sum256([]byte(content))
	mtime := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	up, _, err := e.s.CreateUpload(ctx, u, UploadRequest{ParentID: root.ID, Name: "big.bin", Length: 10, SHA256: sum[:], MtimeMs: mtime.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	up, n, err := e.s.WriteUpload(ctx, u, up.ID, 0, strings.NewReader(content[:4]))
	if err != nil || n != nil || up.Received != 4 {
		t.Fatalf("first chunk: %d %v %v", up.Received, n, err)
	}
	_, _, err = e.s.WriteUpload(ctx, u, up.ID, 2, strings.NewReader("xx"))
	if ae := wantCode(t, err, "upload_offset_mismatch"); ae.Params["offset"] != int64(4) {
		t.Fatalf("params: %v", ae.Params)
	}
	if got, _ := e.s.GetUpload(ctx, u, up.ID); got.Received != 4 {
		t.Fatalf("resume offset %d", got.Received)
	}
	_, n, err = e.s.WriteUpload(ctx, u, up.ID, 4, strings.NewReader(content[4:]))
	if err != nil || n == nil {
		t.Fatalf("last chunk: %v", err)
	}
	st, err := os.Stat(e.disk(u, "files/big.bin"))
	if err != nil || !st.ModTime().Equal(mtime) {
		t.Fatalf("mtime: %v %v", st.ModTime(), err)
	}
	if _, err := e.s.GetUpload(ctx, u, up.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("upload not removed after completion: %v", err)
	}
	if entries, _ := os.ReadDir(e.disk(u, ".uploads")); len(entries) != 0 {
		t.Fatalf("leftover upload files: %v", entries)
	}
}

func TestUploadChecksumMismatch(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	wrong := sha256.Sum256([]byte("something else"))
	up, _, err := e.s.CreateUpload(ctx, u, UploadRequest{ParentID: e.root(u).ID, Name: "f", Length: 3, SHA256: wrong[:]})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = e.s.WriteUpload(ctx, u, up.ID, 0, strings.NewReader("abc"))
	wantCode(t, err, "checksum_mismatch")
	if _, err := os.Stat(e.disk(u, "files/f")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("corrupt upload was published")
	}
	if _, err := e.s.GetUpload(ctx, u, up.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("failed upload not discarded")
	}
}

func TestUploadTooLongBody(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	up, _, _ := e.s.CreateUpload(ctx, u, UploadRequest{ParentID: e.root(u).ID, Name: "f", Length: 3})
	_, _, err := e.s.WriteUpload(ctx, u, up.ID, 0, strings.NewReader("abcdef"))
	wantCode(t, err, "upload_too_large")
	e.s.MaxUploadBytes = 10
	_, _, err = e.s.CreateUpload(ctx, u, UploadRequest{ParentID: e.root(u).ID, Name: "g", Length: 11})
	wantCode(t, err, "upload_too_large")
}

func TestMove(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	a := e.mkdir(u, root.ID, "A")
	b := e.mkdir(u, a.ID, "B")
	f := e.mustUpload(u, root.ID, "f.txt", "x", 0)

	m, err := e.s.Move(ctx, u, f.ID, b.ID, "g.txt", f.Version)
	if err != nil || m.Path != "/A/B/g.txt" || m.Version != 2 {
		t.Fatalf("move: %+v %v", m, err)
	}
	if b, _ := os.ReadFile(e.disk(u, "files/A/B/g.txt")); string(b) != "x" {
		t.Fatal("file not moved on disk")
	}
	_, err = e.s.Move(ctx, u, f.ID, "", "h.txt", 1) // stale version
	wantCode(t, err, "version_conflict")
	if _, err := e.s.Move(ctx, u, a.ID, b.ID, "", 0); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("folder into its child: %v", err)
	}
	if _, err := e.s.Move(ctx, u, a.ID, a.ID, "", 0); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("folder into itself: %v", err)
	}
	if _, err := e.s.Move(ctx, u, root.ID, a.ID, "", 0); !errors.Is(err, ErrRootReadonly) {
		t.Fatalf("move root: %v", err)
	}
	if _, err := e.s.Move(ctx, u, a.ID, f.ID, "", 0); !errors.Is(err, ErrNotADirectory) {
		t.Fatalf("into a file: %v", err)
	}
	e.mkdir(u, root.ID, "C")
	if _, err := e.s.Move(ctx, u, a.ID, "", "C", 0); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("rename onto existing: %v", err)
	}
	// Moving a folder moves its contents' paths.
	if _, err := e.s.Move(ctx, u, a.ID, "", "Z", 0); err != nil {
		t.Fatal(err)
	}
	if got, err := e.s.Get(ctx, u, f.ID); err != nil || got.Path != "/Z/B/g.txt" {
		t.Fatalf("descendant path: %q %v", got.Path, err)
	}
}

func TestTrashRestorePurge(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	docs := e.mkdir(u, root.ID, "Docs")
	f := e.mustUpload(u, docs.ID, "a.txt", "12345", 0)

	if err := e.s.Trash(ctx, u, docs.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.Get(ctx, u, f.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file under trashed folder still visible: %v", err)
	}
	if _, err := e.s.Resolve(ctx, u, "/Docs"); !errors.Is(err, ErrNotFound) {
		t.Fatal("trashed folder still resolvable")
	}
	if _, err := os.Stat(e.disk(u, ".trash/"+docs.ID+"/a.txt")); err != nil {
		t.Fatalf("not moved to trash on disk: %v", err)
	}
	items, _ := e.s.ListTrash(ctx, u)
	if len(items) != 1 || items[0].ID != docs.ID || items[0].OriginalPath != "/Docs" {
		t.Fatalf("trash list: %+v", items)
	}
	if used, _, _ := e.s.Usage(ctx, u); used != 5 {
		t.Fatalf("trash should count towards usage: %d", used)
	}

	// Restoring into an occupied name gets a number.
	e.mkdir(u, root.ID, "Docs")
	r, err := e.s.Restore(ctx, u, docs.ID)
	if err != nil || r.Path != "/Docs (2)" {
		t.Fatalf("restore: %+v %v", r, err)
	}
	if got, err := e.s.Get(ctx, u, f.ID); err != nil || got.Path != "/Docs (2)/a.txt" {
		t.Fatalf("restored child: %q %v", got.Path, err)
	}

	if err := e.s.Trash(ctx, u, docs.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Purge(ctx, u, docs.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.disk(u, ".trash/"+docs.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("purged data still on disk")
	}
	if used, _, _ := e.s.Usage(ctx, u); used != 0 {
		t.Fatalf("usage after purge: %d", used)
	}
	if err := e.s.Purge(ctx, u, docs.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("purge twice: %v", err)
	}
	if err := e.s.Trash(ctx, u, root.ID, 0); !errors.Is(err, ErrRootReadonly) {
		t.Fatalf("trash root: %v", err)
	}
}

func TestPurgeExpiredTrash(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	f := e.mustUpload(u, e.root(u).ID, "old.txt", "x", 0)
	if err := e.s.Trash(ctx, u, f.ID, 0); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.PurgeExpiredTrash(ctx); n != 0 {
		t.Fatal("purged too early")
	}
	e.s.now = func() time.Time { return time.Now().Add(TrashRetention + time.Hour) }
	if n, err := e.s.PurgeExpiredTrash(ctx); n != 1 || err != nil {
		t.Fatalf("purge expired: %d %v", n, err)
	}
}

func TestQuota(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	if _, err := e.db.Exec(`UPDATE users SET quota_bytes = 10 WHERE id = ?`, u); err != nil {
		t.Fatal(err)
	}
	f := e.mustUpload(u, root.ID, "a", "12345678", 0)
	_, err := e.upload(u, root.ID, "b", "12345", 0)
	if ae := wantCode(t, err, "quota_exceeded"); ae.Params["quota_bytes"] != int64(10) || ae.Params["used_bytes"] != int64(8) {
		t.Fatalf("params: %v", ae.Params)
	}
	// Replacing only counts the difference.
	e.mustUpload(u, root.ID, "a", "123456789", f.Version)
}

func TestChangesFeed(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	start, _ := e.s.CurrentCursor(ctx, u)

	a := e.mkdir(u, root.ID, "A")
	f := e.mustUpload(u, a.ID, "f", "1", 0)
	m, _ := e.s.Move(ctx, u, f.ID, "", "g", 0)
	e.s.Move(ctx, u, f.ID, "", "h", m.Version)

	page, err := e.s.Changes(ctx, u, start, 0)
	if err != nil || len(page.Changes) != 2 || page.HasMore {
		t.Fatalf("changes: %+v %v", page, err)
	}
	if page.Changes[0].ID != a.ID || page.Changes[1].Node.Path != "/A/h" || page.Changes[1].Node.Version != 3 {
		t.Fatalf("each node once, latest state: %+v / %+v", page.Changes[0], page.Changes[1].Node)
	}
	if again, _ := e.s.Changes(ctx, u, page.Cursor, 0); len(again.Changes) != 0 {
		t.Fatal("changes after the returned cursor should be empty")
	}

	// Paging.
	p1, _ := e.s.Changes(ctx, u, start, 1)
	p2, _ := e.s.Changes(ctx, u, p1.Cursor, 1)
	if !p1.HasMore || p2.HasMore || p1.Changes[0].ID != a.ID || p2.Changes[0].ID != f.ID {
		t.Fatalf("paging: %+v %+v", p1, p2)
	}

	// Trash shows as deleted; purge as deleted without a node.
	c := page.Cursor
	e.s.Trash(ctx, u, a.ID, 0)
	page, _ = e.s.Changes(ctx, u, c, 0)
	if len(page.Changes) != 1 || !page.Changes[0].Deleted || page.Changes[0].ID != a.ID {
		t.Fatalf("trash change: %+v", page.Changes)
	}
	c = page.Cursor
	e.s.Purge(ctx, u, a.ID)
	page, _ = e.s.Changes(ctx, u, c, 0)
	if len(page.Changes) != 1 || !page.Changes[0].Deleted || page.Changes[0].Node != nil {
		t.Fatalf("purge change: %+v", page.Changes)
	}
}

func TestSnapshotPaging(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	sub := e.mkdir(u, root.ID, "sub")
	for _, n := range []string{"1", "2", "3", "4"} {
		e.mustUpload(u, sub.ID, n, n, 0)
	}
	trashed := e.mkdir(u, root.ID, "trashed")
	e.mustUpload(u, trashed.ID, "hidden", "x", 0)
	e.s.Trash(ctx, u, trashed.ID, 0)

	seen := map[string]string{}
	var cursor int64 = -1
	tok := ""
	for pages := 0; ; pages++ {
		p, err := e.s.Snapshot(ctx, u, root, tok, 2)
		if err != nil {
			t.Fatal(err)
		}
		if cursor == -1 {
			cursor = p.Cursor
		} else if p.Cursor != cursor {
			t.Fatal("cursor changed between pages")
		}
		for _, n := range p.Nodes {
			seen[n.ID] = n.Path
		}
		if tok = p.NextPageToken; tok == "" {
			break
		}
		if pages > 10 {
			t.Fatal("too many pages")
		}
	}
	if len(seen) != 6 { // root, sub, 4 files; nothing from the trash
		t.Fatalf("snapshot saw %d nodes: %v", len(seen), seen)
	}
	if seen[sub.ID] != "/sub" {
		t.Fatalf("paths: %v", seen)
	}
	if _, err := e.s.Snapshot(ctx, u, root, "garbage!", 2); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("bad token: %v", err)
	}
}

func TestUsersAreIsolated(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.user("alice"), e.user("bob")
	af := e.mustUpload(alice, e.root(alice).ID, "secret.txt", "s", 0)
	ad := e.mkdir(alice, e.root(alice).ID, "Private")
	bobRoot := e.root(bob)

	if _, err := e.s.Get(ctx, bob, af.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, _, err := e.s.Open(ctx, bob, af.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open: %v", err)
	}
	if _, err := e.s.Children(ctx, bob, ad.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("children: %v", err)
	}
	if _, err := e.s.Move(ctx, bob, af.ID, bobRoot.ID, "", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("move: %v", err)
	}
	if err := e.s.Trash(ctx, bob, af.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("trash: %v", err)
	}
	if _, err := e.s.Mkdir(ctx, bob, ad.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mkdir in other user's folder: %v", err)
	}
	if _, err := e.upload(bob, ad.ID, "x", "x", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("upload into other user's folder: %v", err)
	}
	up, _, _ := e.s.CreateUpload(ctx, alice, UploadRequest{ParentID: e.root(alice).ID, Name: "u", Length: 5})
	if _, _, err := e.s.WriteUpload(ctx, bob, up.ID, 0, strings.NewReader("hacks")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("write other user's upload: %v", err)
	}
	if page, _ := e.s.Changes(ctx, bob, 0, 0); len(page.Changes) != 0 {
		t.Fatalf("bob sees alice's changes: %+v", page.Changes)
	}
}

func TestEventsPublished(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	ch, cancel := e.s.Events.Subscribe(u)
	defer cancel()
	e.mkdir(u, e.root(u).ID, "x")
	select {
	case c := <-ch:
		if cur, _ := e.s.CurrentCursor(ctx, u); c != cur {
			t.Fatalf("event cursor %d, current %d", c, cur)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	e.s.Events.Close()
	if _, ok := <-ch; ok {
		t.Fatal("channel not closed on broker close")
	}
}
