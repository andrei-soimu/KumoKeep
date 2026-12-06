package files

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// external writes a file into a user's files folder behind KumoKeep's back,
// with a modification time old enough for a rescan to pick it up.
func (e *env) external(user, rel, content string) {
	e.t.Helper()
	p := e.disk(user, filepath.Join("files", rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		e.t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	if err := os.Chtimes(p, old, old); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) rescan(user string) RescanStats {
	e.t.Helper()
	st, err := e.s.Rescan(ctx, user)
	if err != nil {
		e.t.Fatalf("rescan: %v", err)
	}
	return st
}

func (e *env) resolve(user, p string) Node {
	e.t.Helper()
	n, err := e.s.Resolve(ctx, user, p)
	if err != nil {
		e.t.Fatalf("resolve %q: %v", p, err)
	}
	return n
}

// changedIDs returns the ids in the feed after cursor, and whether each is deleted.
func (e *env) changedIDs(user string, cursor int64) map[string]bool {
	e.t.Helper()
	page, err := e.s.Changes(ctx, user, cursor, MaxPageSize)
	if err != nil {
		e.t.Fatalf("changes(%d): %v", cursor, err)
	}
	out := map[string]bool{}
	for _, c := range page.Changes {
		out[c.ID] = c.Deleted
	}
	return out
}

func TestRescanAddsUpdatesAndRemoves(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	tracked := e.mustUpload(u, e.root(u).ID, "tracked.txt", "hello", 0)
	before, _ := e.s.CurrentCursor(ctx, u)

	e.external(u, "Imported/2026/notes.md", "# Notes")
	e.external(u, "loose.txt", "loose")
	if st := e.rescan(u); st.Added != 4 || st.Updated+st.Removed+st.Skipped != 0 {
		t.Fatalf("first rescan: %+v, want 4 added (2 folders, 2 files)", st)
	}
	notes := e.resolve(u, "/Imported/2026/notes.md")
	if want := sha256.Sum256([]byte("# Notes")); !bytes.Equal(notes.Sha256, want[:]) || notes.Size != 7 || notes.Mime != "text/markdown; charset=utf-8" {
		t.Fatalf("indexed file: size %d mime %q", notes.Size, notes.Mime)
	}
	if ch := e.changedIDs(u, before); len(ch) != 4 || ch[notes.ID] {
		t.Fatalf("feed after rescan: %v", ch)
	}
	if st := e.rescan(u); st.Changed() || st.Skipped != 0 {
		t.Fatalf("second rescan should find nothing: %+v", st)
	}

	// Content edited outside KumoKeep.
	cur, _ := e.s.CurrentCursor(ctx, u)
	e.external(u, "tracked.txt", "hello, world")
	if st := e.rescan(u); st.Updated != 1 || st.Added+st.Removed != 0 {
		t.Fatalf("edit: %+v", st)
	}
	n := e.resolve(u, "/tracked.txt")
	if n.ID != tracked.ID || n.Version != tracked.Version+1 || n.Size != 12 {
		t.Fatalf("edited node: id kept %v, version %d, size %d", n.ID == tracked.ID, n.Version, n.Size)
	}
	if ch := e.changedIDs(u, cur); len(ch) != 1 {
		t.Fatalf("feed after edit: %v", ch)
	}

	// Only the timestamp changed: index follows, but nothing to sync.
	cur, _ = e.s.CurrentCursor(ctx, u)
	e.external(u, "tracked.txt", "hello, world")
	touched := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	os.Chtimes(e.disk(u, "files/tracked.txt"), touched, touched)
	if st := e.rescan(u); st.Changed() {
		t.Fatalf("touch: %+v", st)
	}
	if n := e.resolve(u, "/tracked.txt"); n.MtimeMs != touched.UnixMilli() || n.Version != tracked.Version+1 {
		t.Fatalf("touch: mtime %d version %d", n.MtimeMs, n.Version)
	}
	if ch := e.changedIDs(u, cur); len(ch) != 0 {
		t.Fatalf("touch must not reach the feed: %v", ch)
	}

	// Deleted outside KumoKeep: a folder with contents, and a file.
	imported := e.resolve(u, "/Imported")
	os.RemoveAll(e.disk(u, "files/Imported"))
	os.Remove(e.disk(u, "files/loose.txt"))
	if st := e.rescan(u); st.Removed != 2 {
		t.Fatalf("delete: %+v", st)
	}
	if _, err := e.s.Get(ctx, u, notes.ID); err != ErrNotFound {
		t.Fatalf("contents of a removed folder: %v", err)
	}
	if ch := e.changedIDs(u, cur); !ch[imported.ID] || len(ch) != 2 {
		t.Fatalf("feed after delete: %v", ch)
	}
}

func TestRescanSkipsWhatItCantIndex(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	e.root(u)
	files := e.disk(u, "files")

	// Still being written: too recent.
	os.MkdirAll(files, 0o700)
	if err := os.WriteFile(filepath.Join(files, "fresh.bin"), []byte("..."), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlinks are never followed or indexed, even pointing inside.
	e.external(u, "real.txt", "x")
	os.Symlink("real.txt", filepath.Join(files, "link.txt"))
	os.Symlink("/etc/passwd", filepath.Join(files, "escape"))
	// Not a valid KumoKeep name.
	e.external(u, `back\slash.txt`, "x")

	st := e.rescan(u)
	if st.Added != 1 || st.Skipped != 4 {
		t.Fatalf("got %+v, want 1 added (real.txt), 4 skipped", st)
	}
	kids, _ := e.s.Children(ctx, u, e.root(u).ID)
	if len(kids) != 1 || kids[0].Name != "real.txt" {
		t.Fatalf("children: %v", kids)
	}

	// Once it settles, it's picked up.
	e.s.now = func() time.Time { return time.Now().Add(time.Minute) }
	if st := e.rescan(u); st.Added != 1 {
		t.Fatalf("settled: %+v", st)
	}
}

func TestRescanNormalisesNames(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	e.root(u)
	e.external(u, "Café.txt", "nfd") // as written by macOS
	if st := e.rescan(u); st.Added != 1 {
		t.Fatalf("%+v", st)
	}
	n := e.resolve(u, "/Café.txt")
	if _, err := os.Stat(e.disk(u, "files/Café.txt")); err != nil {
		t.Fatalf("not renamed to NFC on disk: %v", err)
	}
	f, _, err := e.s.Open(ctx, u, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	// Both forms present: the NFD one can't take the name, so it's left alone.
	e.external(u, "Café.txt", "other")
	if st := e.rescan(u); st.Skipped != 1 || st.Changed() {
		t.Fatalf("collision: %+v", st)
	}
}

func TestRescanKindChange(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	f := e.mustUpload(u, e.root(u).ID, "thing", "a file", 0)
	os.Remove(e.disk(u, "files/thing"))
	e.external(u, "thing/inside.txt", "now a folder")

	st := e.rescan(u)
	if st.Removed != 1 || st.Added != 2 {
		t.Fatalf("%+v", st)
	}
	if d := e.resolve(u, "/thing"); !d.IsDir() || d.ID == f.ID {
		t.Fatalf("expected a new folder node, got %+v", d)
	}
	e.resolve(u, "/thing/inside.txt")
}

func TestRescanDropsTrashWithoutData(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	f := e.mustUpload(u, e.root(u).ID, "gone.txt", "x", 0)
	keep := e.mustUpload(u, e.root(u).ID, "kept.txt", "x", 0)
	e.s.Trash(ctx, u, f.ID, 0)
	e.s.Trash(ctx, u, keep.ID, 0)
	os.Remove(e.disk(u, trashPath(f.ID)))

	if st := e.rescan(u); st.Removed != 1 {
		t.Fatalf("%+v", st)
	}
	items, _ := e.s.ListTrash(ctx, u)
	if len(items) != 1 || items[0].ID != keep.ID {
		t.Fatalf("trash: %v", items)
	}
}

func TestRescanLeavesConcurrentChangesAlone(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	f := e.mustUpload(u, e.root(u).ID, "a.txt", "one", 0)
	e.external(u, "a.txt", "two!")

	// Simulate an upload landing between hashing and applying: the rescan
	// saw version 1, the index is now at version 2.
	r := &rescan{s: e.s, userID: u}
	root, _ := e.s.openRoot(u)
	defer root.Close()
	r.root = root
	fi, _ := root.Lstat(diskPath("/a.txt"))
	e.mustUpload(u, e.root(u).ID, "a.txt", "three", f.Version)
	stale := f.Node
	if err := r.file(ctx, e.root(u), "a.txt", fi, &stale); err != nil {
		t.Fatal(err)
	}
	if r.st.Updated != 0 || r.st.Skipped != 1 {
		t.Fatalf("%+v", r.st)
	}
	if n := e.resolve(u, "/a.txt"); n.Size != 5 || n.Version != 2 {
		t.Fatalf("upload was overwritten: size %d version %d", n.Size, n.Version)
	}
}

func TestPurgeKeepsSeparatelyTrashedChildren(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	dir := e.mkdir(u, e.root(u).ID, "Folder")
	a := e.mustUpload(u, dir.ID, "a.txt", "keep me", 0)
	if err := e.s.Trash(ctx, u, a.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Trash(ctx, u, dir.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Purge(ctx, u, dir.ID); err != nil {
		t.Fatal(err)
	}
	items, _ := e.s.ListTrash(ctx, u)
	if len(items) != 1 || items[0].ID != a.ID {
		t.Fatalf("trash after purging the folder: %v", items)
	}
	r, err := e.s.Restore(ctx, u, a.ID)
	if err != nil || r.Path != "/a.txt" {
		t.Fatalf("restore: %v %v", r.Path, err)
	}
}

func TestEmptyTrash(t *testing.T) {
	e := newEnv(t)
	u, bob := e.user("alice"), e.user("bob")
	dir := e.mkdir(u, e.root(u).ID, "Folder")
	a := e.mustUpload(u, dir.ID, "a.txt", "inside, trashed first", 0)
	b := e.mustUpload(u, e.root(u).ID, "b.txt", "top", 0)
	kept := e.mustUpload(u, e.root(u).ID, "kept.txt", "not trashed", 0)
	other := e.mustUpload(bob, e.root(bob).ID, "bob.txt", "bob's", 0)
	for _, id := range []string{a.ID, dir.ID, b.ID} {
		if err := e.s.Trash(ctx, u, id, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.s.Trash(ctx, bob, other.ID, 0); err != nil {
		t.Fatal(err)
	}
	n, err := e.s.EmptyTrash(ctx, u)
	if err != nil || n != 3 {
		t.Fatalf("empty: %d %v", n, err)
	}
	if items, _ := e.s.ListTrash(ctx, u); len(items) != 0 {
		t.Fatalf("left in the trash: %v", items)
	}
	if _, err := e.s.Get(ctx, u, kept.ID); err != nil {
		t.Fatalf("a file not in the trash went: %v", err)
	}
	if used, _, _ := e.s.Usage(ctx, u); used != kept.Size {
		t.Fatalf("usage after emptying: %d", used)
	}
	if items, _ := e.s.ListTrash(ctx, bob); len(items) != 1 {
		t.Fatalf("another user's trash: %v", items)
	}
	if n, err := e.s.EmptyTrash(ctx, u); err != nil || n != 0 {
		t.Fatalf("empty again: %d %v", n, err)
	}
}

func TestPruneJournal(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	f := e.mustUpload(u, root.ID, "f.txt", "1", 0)
	e.mustUpload(u, root.ID, "f.txt", "22", f.Version)
	d := e.mkdir(u, root.ID, "d")
	e.s.Move(ctx, u, f.ID, d.ID, "", 0)
	gone := e.mustUpload(u, root.ID, "gone.txt", "x", 0)
	e.s.Trash(ctx, u, gone.ID, 0)
	e.s.Purge(ctx, u, gone.ID)
	latest, _ := e.s.CurrentCursor(ctx, u)

	feeds := map[int64]map[string]bool{}
	for c := int64(0); c <= latest; c++ {
		feeds[c] = e.changedIDs(u, c)
	}

	// Compaction: invisible to every cursor.
	st, err := e.s.PruneJournal(ctx)
	if err != nil || st.Compacted == 0 || st.Expired != 0 {
		t.Fatalf("prune: %+v %v", st, err)
	}
	for c := int64(0); c <= latest; c++ {
		got := e.changedIDs(u, c)
		if len(got) != len(feeds[c]) {
			t.Fatalf("cursor %d: %v, was %v", c, got, feeds[c])
		}
		for id, del := range feeds[c] {
			if got[id] != del {
				t.Fatalf("cursor %d: %v, was %v", c, got, feeds[c])
			}
		}
	}
	var rows int
	e.db.QueryRow(`SELECT COUNT(*) FROM changes WHERE user_id = ?`, u).Scan(&rows)
	if rows != 3 { // f, d, gone
		t.Fatalf("%d journal rows after compaction, want 3", rows)
	}

	// Old deletion records expire; older cursors must resync.
	e.s.now = func() time.Time { return time.Now().Add(JournalRetention + time.Hour) }
	if st, err := e.s.PruneJournal(ctx); err != nil || st.Expired != 1 {
		t.Fatalf("expire: %+v %v", st, err)
	}
	if _, err := e.s.Changes(ctx, u, latest-1, 0); err == nil {
		t.Fatal("cursor before the floor should be rejected")
	} else {
		wantCode(t, err, "cursor_expired")
	}
	// The purge was the newest entry: the current cursor must not go back.
	if c, _ := e.s.CurrentCursor(ctx, u); c != latest {
		t.Fatalf("current cursor %d, want %d", c, latest)
	}
	snap, err := e.s.Snapshot(ctx, u, root, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if page, err := e.s.Changes(ctx, u, snap.Cursor, 0); err != nil || len(page.Changes) != 0 {
		t.Fatalf("changes from a fresh snapshot: %v %v", page, err)
	}
}

// Rescans running alongside uploads, moves and deletes must never leave the
// index disagreeing with the disk.
func TestRescanConcurrentWithWrites(t *testing.T) {
	e := newEnv(t)
	u := e.user("alice")
	root := e.root(u)
	dir := e.mkdir(u, root.ID, "d")
	e.s.now = func() time.Time { return time.Now().Add(time.Minute) } // everything is settled

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 40; i++ {
			name := "f" + string(rune('a'+i%5)) + ".txt"
			n, err := e.upload(u, root.ID, name, "content", AnyVersion)
			if err != nil {
				continue // a rescan may have indexed an external copy first
			}
			switch i % 3 {
			case 0:
				e.s.Move(ctx, u, n.ID, dir.ID, "", 0)
			case 1:
				e.s.Trash(ctx, u, n.ID, 0)
			}
			if i%4 == 0 {
				e.external(u, "ext"+name, "external")
			}
		}
	}()
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		if _, err := e.s.Rescan(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	e.rescan(u)
	if st := e.rescan(u); st.Changed() || st.Skipped != 0 {
		t.Fatalf("index and disk still differ after settling: %+v", st)
	}
	// Every live node exists on disk with its indexed size.
	snap, err := e.s.Snapshot(ctx, u, root, "", MaxPageSize)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range snap.Nodes {
		fi, err := os.Lstat(e.disk(u, filepath.Join("files", n.Path)))
		if err != nil || !n.IsDir() && fi.Size() != n.Size {
			t.Fatalf("%s: %v", n.Path, err)
		}
	}
}
