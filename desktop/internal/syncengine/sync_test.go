package syncengine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/testserver"
)

func TestTwoWaySync(t *testing.T) {
	a, b := pairOf(t)
	a.write("hello.txt", "hello")
	a.write("Docs/Report 2026.md", "# Report")
	a.write("Docs/Deep/nested/città.txt", "unicode")
	a.write("empty.bin", "")
	os.Mkdir(filepath.Join(a.dir, "Empty folder"), 0o755)

	if r := a.pass(); r.Uploaded != 8 {
		t.Fatalf("first upload: %+v", r)
	}
	if r := a.pass(); r.Changed() {
		t.Fatalf("second pass should be idle: %+v", r)
	}
	if r := b.pass(); r.Downloaded != 8 {
		t.Fatalf("first download: %+v", r)
	}
	sameTrees(t, a, b)

	// Edits and additions flow the other way.
	b.write("hello.txt", "hello, world")
	b.write("Docs/new.txt", "new")
	b.settle()
	if r := a.pass(); r.Downloaded != 2 {
		t.Fatalf("pull edits: %+v", r)
	}
	sameTrees(t, a, b)
	if r := b.pass(); r.Changed() {
		t.Fatalf("own changes echoed back: %+v", r)
	}
}

func TestFirstSyncWithSameContentOnBothSides(t *testing.T) {
	a, b := pairOf(t)
	a.write("same.txt", "identical")
	a.write("diff.txt", "from a")
	a.settle()
	b.write("same.txt", "identical")
	b.write("diff.txt", "from b")
	r := b.pass()
	if r.Downloaded != 0 || r.Conflicts != 1 {
		t.Fatalf("%+v", r)
	}
	b.settle()
	a.settle()
	sameTrees(t, a, b)
	if got, _ := a.read("diff.txt"); got != "from a" {
		t.Fatalf("server version should keep the name, got %q", got)
	}
}

func TestConflictKeepsBoth(t *testing.T) {
	a, b := pairOf(t)
	a.write("plan.md", "v1")
	a.settle()
	b.settle()

	a.write("plan.md", "edited on alpha")
	b.write("plan.md", "edited on beta!")
	a.settle()
	if r := b.pass(); r.Conflicts != 1 {
		t.Fatalf("expected a conflict: %+v", r)
	}
	if got, _ := b.read("plan.md"); got != "edited on alpha" {
		t.Fatalf("server version should keep the name: %q", got)
	}
	var copyName string
	for _, f := range b.tree() {
		if strings.Contains(f, "conflict from beta") {
			copyName = strings.SplitN(f, "=", 2)[0]
			if !strings.HasSuffix(f, "=edited on beta!") || !strings.HasSuffix(copyName, ".md") {
				t.Fatalf("conflict copy: %q", f)
			}
		}
	}
	if copyName == "" {
		t.Fatalf("no conflict copy in %v", b.tree())
	}
	cs, _ := b.engine.DB.Conflicts(context.Background(), b.pair.ID)
	if len(cs) != 1 || cs[0].ConflictPath != copyName {
		t.Fatalf("conflicts: %+v", cs)
	}
	b.settle() // uploads the copy
	a.settle()
	sameTrees(t, a, b)

	// Deleting the copy resolves the conflict.
	os.Remove(filepath.Join(b.dir, copyName))
	b.settle()
	if cs, _ := b.engine.DB.Conflicts(context.Background(), b.pair.ID); len(cs) != 0 {
		t.Fatalf("conflict not cleared: %+v", cs)
	}
}

func TestDeletesGoToTrash(t *testing.T) {
	a, b := pairOf(t)
	a.write("keep.txt", "k")
	a.write("drop.txt", "d")
	a.write("Folder/one.txt", "1")
	a.write("Folder/Sub/two.txt", "2")
	a.settle()
	b.settle()

	os.Remove(filepath.Join(a.dir, "drop.txt"))
	os.RemoveAll(filepath.Join(a.dir, "Folder"))
	if r := a.pass(); r.DeletedRemote != 2 {
		t.Fatalf("a folder goes to the server trash as one item: %+v", r)
	}
	if r := b.pass(); r.DeletedLocal != 2 {
		t.Fatalf("%+v", r)
	}
	sameTrees(t, a, b)
	if got := trashCount(t); len(got) != 2 {
		t.Fatalf("desktop trash: %v", got)
	}

	// The server trash holds them as two items.
	resp, err := testserver.Browser("GET", "/api/v1/trash", nil)
	if err != nil {
		t.Fatal(err)
	}
	var tr struct {
		Items []struct {
			OriginalPath string `json:"original_path"`
		}
	}
	json.NewDecoder(resp.Body).Decode(&tr)
	resp.Body.Close()
	n := 0
	for _, it := range tr.Items {
		if strings.HasPrefix(it.OriginalPath, remoteName(t)+"/") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("server trash items for this test: %d (%+v)", n, tr.Items)
	}
}

func TestEditWinsOverDelete(t *testing.T) {
	a, b := pairOf(t)
	a.write("Shared/edited.txt", "v1")
	a.write("Shared/untouched.txt", "u")
	a.settle()
	b.settle()

	b.write("Shared/edited.txt", "v2 from beta")
	b.settle()
	os.RemoveAll(filepath.Join(a.dir, "Shared"))
	a.settle()
	if got, ok := a.read("Shared/edited.txt"); !ok || got != "v2 from beta" {
		t.Fatalf("the edit should survive the folder delete: %q %v", got, ok)
	}
	if _, ok := a.read("Shared/untouched.txt"); ok {
		t.Fatal("the unchanged file should stay deleted")
	}
	b.settle()
	sameTrees(t, a, b)
}

func TestRenamesDontRetransfer(t *testing.T) {
	a, b := pairOf(t)
	big := strings.Repeat("photo bytes ", 10000)
	a.write("Photos/IMG_0001.jpg", big)
	a.settle()
	b.settle()

	os.MkdirAll(filepath.Join(a.dir, "Photos/2026"), 0o755)
	if err := os.Rename(filepath.Join(a.dir, "Photos/IMG_0001.jpg"), filepath.Join(a.dir, "Photos/2026/Beach.jpg")); err != nil {
		t.Fatal(err)
	}
	if r := a.pass(); r.Moved != 1 || r.Uploaded != 1 || r.DeletedRemote != 0 { // 1 upload = the new folder
		t.Fatalf("local rename: %+v", r)
	}
	if r := b.pass(); r.Moved != 1 || r.Downloaded != 1 || r.DeletedLocal != 0 {
		t.Fatalf("remote rename: %+v", r)
	}
	sameTrees(t, a, b)
	a.settle()
	b.settle()
}

func TestKindChange(t *testing.T) {
	a, b := pairOf(t)
	a.write("thing", "a file")
	a.settle()
	b.settle()
	os.Remove(filepath.Join(a.dir, "thing"))
	a.write("thing/inside.txt", "now a folder")
	a.settle()
	b.settle()
	sameTrees(t, a, b)
	if got := trashCount(t); len(got) != 1 || got[0] != "thing" {
		t.Fatalf("beta's old file should be in its trash: %v", got)
	}
}

func TestMassDeleteGuard(t *testing.T) {
	a, b := pairOf(t)
	for i := 0; i < 12; i++ {
		a.write(filepath.Join("Many", "f"+string(rune('a'+i))+".txt"), "x")
	}
	a.settle()
	b.settle()

	// Like an unmounted disk: everything vanishes locally.
	os.RemoveAll(filepath.Join(a.dir, "Many"))
	if r := a.pass(); !r.Held || r.DeletedRemote != 0 {
		t.Fatalf("should hold: %+v", r)
	}
	st, _ := a.engine.DB.Status(context.Background(), a.pair.ID)
	if st.HeldRemote != 12 || st.HeldLocal != 0 {
		t.Fatalf("status: %+v", st)
	}
	if r := b.pass(); r.Changed() {
		t.Fatalf("nothing reached the server: %+v", r)
	}

	a.engine.DB.AllowDeletes(context.Background(), a.pair.ID)
	if r := a.pass(); r.Held || r.DeletedRemote != 1 {
		t.Fatalf("approved: %+v", r)
	}
	if st, _ := a.engine.DB.Status(context.Background(), a.pair.ID); st.HeldRemote != 0 || st.AllowDeletes {
		t.Fatalf("approval should be used up: %+v", st)
	}
	// Beta sees 12 deletions coming from the server: held there too.
	if r := b.pass(); !r.Held || r.DeletedLocal != 0 {
		t.Fatalf("beta should hold too: %+v", r)
	}
	b.engine.DB.AllowDeletes(context.Background(), b.pair.ID)
	b.settle()
	sameTrees(t, a, b)
}

func TestMissingFoldersPauseThePair(t *testing.T) {
	a, b := pairOf(t)
	a.write("x.txt", "x")
	a.settle()
	b.settle()

	os.RemoveAll(a.dir)
	res, err := a.engine.Pass(context.Background())
	if err != nil || len(res[a.pair.ID].Errors) != 1 || !strings.Contains(res[a.pair.ID].Errors[0], "local folder is missing") {
		t.Fatalf("%+v %v", res[a.pair.ID], err)
	}
	if r := b.pass(); r.Changed() {
		t.Fatalf("server untouched: %+v", r)
	}

	// The server folder renamed away: beta must not delete its copy.
	root, _ := b.engine.API.Resolve(context.Background(), remoteName(t))
	if _, err := b.engine.API.Move(context.Background(), root.ID, "", strings.TrimPrefix(remoteName(t), "/")+"-renamed", 0); err != nil {
		t.Fatal(err)
	}
	res, _ = b.engine.Pass(context.Background())
	if errs := res[b.pair.ID].Errors; len(errs) != 1 || !strings.Contains(errs[0], "server folder is missing") {
		t.Fatalf("%+v", res[b.pair.ID])
	}
	if _, ok := b.read("x.txt"); !ok {
		t.Fatal("local copy deleted")
	}
}

func TestIgnoreRules(t *testing.T) {
	a, b := pairOf(t)
	a.write(".kumokeepignore", "*.tmp\nbuild/\n")
	a.write("keep.txt", "k")
	a.write("scratch.tmp", "t")
	a.write("build/out.o", "o")
	a.write("doc.swp", "swap") // built-in default
	a.write(".git/HEAD", "ref")
	a.settle()
	b.settle()
	got := strings.Join(b.tree(), " ")
	if got != ".kumokeepignore=*.tmp\nbuild/\n keep.txt=k" {
		t.Fatalf("beta got: %q", got)
	}
}

func TestNestedPairsExcludeEachOther(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := remoteName(t)
	a := newDevice(t, "alpha", r)
	notes := t.TempDir()
	np, err := a.engine.Config.NewPair(notes, r+"/Notes")
	if err != nil {
		t.Fatal(err)
	}
	a.engine.Config.Pairs = append(a.engine.Config.Pairs, np)

	a.write("top.txt", "top")
	a.write("Notes/stray.md", "inside the files pair's Notes folder")
	os.WriteFile(filepath.Join(notes, "idea.md"), []byte("# Idea"), 0o644)
	a.settle()

	b := newDevice(t, "beta", r)
	b.settle()
	got := strings.Join(b.tree(), " ")
	if got != "Notes/ Notes/idea.md=# Idea top.txt=top" {
		t.Fatalf("beta (whole folder) got %q", got)
	}
	// alpha's files pair left its own Notes/ alone; the Notes pair owns it.
	if _, ok := a.read("Notes/stray.md"); !ok {
		t.Fatal("stray file touched")
	}
	if _, err := os.Stat(filepath.Join(a.dir, "Notes", "idea.md")); err == nil {
		t.Fatal("the files pair shouldn't download the Notes pair's content")
	}
}

func TestRestoredFolderReappears(t *testing.T) {
	a, b := pairOf(t)
	a.write("Album/1.jpg", "one")
	a.write("Album/2.jpg", "two")
	a.settle()
	b.settle()
	album, _ := a.engine.API.Resolve(context.Background(), remoteName(t)+"/Album")
	os.RemoveAll(filepath.Join(a.dir, "Album"))
	a.settle()
	b.settle()

	resp, err := testserver.Browser("POST", "/api/v1/trash/"+album.ID+"/restore", nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("restore: %v %d", err, resp.StatusCode)
	}
	resp.Body.Close()
	if r := b.pass(); r.Downloaded != 3 {
		t.Fatalf("restored folder and its contents: %+v", r)
	}
	a.settle()
	sameTrees(t, a, b)
}

func TestCursorExpiredResnapshots(t *testing.T) {
	a, b := pairOf(t)
	a.write("one.txt", "1")
	a.settle()
	b.settle()
	a.write("two.txt", "2")
	a.settle()

	// Simulate the server pruning its journal past beta's cursor.
	cur, _, _ := b.engine.DB.Cursor(context.Background())
	if err := raiseJournalFloor(cur + 1); err != nil { // alpha has written past it
		t.Fatal(err)
	}
	t.Cleanup(func() { raiseJournalFloor(0) })
	if r := b.pass(); r.Downloaded != 1 || r.DeletedLocal != 0 {
		t.Fatalf("after resnapshot: %+v", r)
	}
	sameTrees(t, a, b)
}

func TestPairValidation(t *testing.T) {
	c := &config.Config{}
	d := t.TempDir()
	p, err := c.NewPair(d, "Files")
	if err != nil || p.Remote != "/Files" {
		t.Fatalf("%+v %v", p, err)
	}
	c.Pairs = append(c.Pairs, p)
	if _, err := c.NewPair(filepath.Join(d), "/Other"); err == nil {
		t.Fatal("same local folder accepted")
	}
	inner := filepath.Join(d, "inner")
	os.Mkdir(inner, 0o755)
	if _, err := c.NewPair(inner, "/Other"); err == nil {
		t.Fatal("nested local folder accepted")
	}
	if _, err := c.NewPair(t.TempDir(), "/Files"); err == nil {
		t.Fatal("same server folder accepted")
	}
	if _, err := c.NewPair(t.TempDir(), "/Files/Sub"); err != nil {
		t.Fatalf("nested server folder refused: %v", err)
	}
	if _, err := c.NewPair(t.TempDir(), "/../etc"); err == nil {
		t.Fatal("bad server path accepted")
	}
}

func TestFileBeingWrittenIsLeftAlone(t *testing.T) {
	a, b := pairOf(t)
	a.write("report.txt", "from alpha")
	a.settle()

	// Beta is writing a file with the same name right now.
	b.engine.Settle = DefaultSettle
	p := filepath.Join(b.dir, "report.txt")
	os.WriteFile(p, []byte("beta, still typing"), 0o644)
	r := b.pass()
	if !r.Retry || r.Downloaded != 0 || r.Conflicts != 0 {
		t.Fatalf("busy file touched: %+v", r)
	}
	if got, _ := b.read("report.txt"); got != "beta, still typing" {
		t.Fatalf("overwritten: %q", got)
	}
	// Once it settles, both versions are kept.
	old := time.Now().Add(-time.Minute)
	os.Chtimes(p, old, old)
	if r := b.pass(); r.Conflicts != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestFolderRename(t *testing.T) {
	a, b := pairOf(t)
	a.write("Trip/day1.jpg", strings.Repeat("1", 5000))
	a.write("Trip/day2.jpg", strings.Repeat("2", 5000))
	a.settle()
	b.settle()

	// Renamed locally on alpha.
	os.Rename(filepath.Join(a.dir, "Trip"), filepath.Join(a.dir, "Sicily 2026"))
	if r := a.pass(); r.Moved != 2 || r.DeletedRemote != 1 || r.Uploaded != 1 {
		t.Fatalf("local folder rename: %+v", r)
	}
	if r := b.pass(); r.Moved != 2 || r.DeletedLocal != 1 || r.Downloaded != 1 {
		t.Fatalf("seen from beta: %+v", r)
	}
	sameTrees(t, a, b)

	// Renamed on the server: the files keep their ids.
	dir, _ := a.engine.API.Resolve(context.Background(), remoteName(t)+"/Sicily 2026")
	if _, err := a.engine.API.Move(context.Background(), dir.ID, "", "Sicilia", 0); err != nil {
		t.Fatal(err)
	}
	if r := a.pass(); r.Moved != 2 || r.Downloaded != 1 || r.DeletedLocal != 1 {
		t.Fatalf("server folder rename: %+v", r)
	}
	b.settle()
	a.settle()
	sameTrees(t, a, b)
	if got := strings.Join(a.tree(), " "); !strings.HasPrefix(got, "Sicilia/ Sicilia/day1.jpg=") {
		t.Fatalf("%s", got)
	}
}
