package syncengine

// End-to-end tests: a real KumoKeep server (built from ../server), signed
// in through the real browser flow, with two "devices" syncing one folder.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"database/sql"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/testserver"
)

func TestMain(m *testing.M) { testserver.Main(m) }

type memTokens struct {
	mu  sync.Mutex
	tok string
}

func (m *memTokens) Load() (string, error) { m.mu.Lock(); defer m.mu.Unlock(); return m.tok, nil }
func (m *memTokens) Save(t string) error   { m.mu.Lock(); defer m.mu.Unlock(); m.tok = t; return nil }

// device is one sync client: its own folder, state and sign-in.
type device struct {
	t      *testing.T
	name   string
	dir    string
	engine *Engine
	pair   config.Pair
}

// newDevice signs a client in through the browser flow (approving in the
// signed-in browser session) and pairs dir with remote.
func newDevice(t *testing.T, name, remote string) *device {
	t.Helper()
	c := signedIn(t, name)
	stateDir := t.TempDir()
	db, err := state.Open(context.Background(), filepath.Join(stateDir, "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	d := &device{t: t, name: name, dir: t.TempDir()}
	cfg := &config.Config{Server: testserver.URL}
	d.pair, err = cfg.NewPair(d.dir, remote)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pairs = append(cfg.Pairs, d.pair)
	d.engine = &Engine{API: c, DB: db, Config: cfg, Host: name, Settle: time.Nanosecond, Workers: 4,
		Log: slog.New(slog.NewTextHandler(testLogOut(), nil))}
	return d
}

// Signed-in clients are reused across tests: the server allows a limited
// number of sign-ins per address.
var clients sync.Map

func signedIn(t *testing.T, name string) *api.Client {
	if c, ok := clients.Load(name); ok {
		return c.(*api.Client)
	}
	c := api.New(testserver.URL, &memTokens{}, "kumokeep-sync-test")
	_, err := login.Login(context.Background(), c, login.Request{
		DeviceName: name,
		Timeout:    10 * time.Second,
		Open: func(approval string) {
			if err := testserver.Approve(approval, true); err != nil {
				t.Error(err)
			}
		},
	})
	if err != nil {
		t.Fatalf("login %s: %v", name, err)
	}
	clients.Store(name, c)
	return c
}

// pass runs one sync pass and returns this pair's result.
func (d *device) pass() *PairResult {
	d.t.Helper()
	res, err := d.engine.Pass(context.Background())
	if err != nil {
		d.t.Fatalf("%s: pass: %v", d.name, err)
	}
	r := res[d.pair.ID]
	if len(r.Errors) > 0 {
		d.t.Fatalf("%s: pass errors: %v", d.name, r.Errors)
	}
	return r
}

// settle passes until nothing changes (at most a few times).
func (d *device) settle() {
	d.t.Helper()
	for i := 0; i < 5; i++ {
		if r := d.pass(); !r.Changed() && !r.Retry {
			return
		}
	}
	d.t.Fatalf("%s: still changing after 5 passes", d.name)
}

func (d *device) write(rel, content string) {
	d.t.Helper()
	p := filepath.Join(d.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		d.t.Fatal(err)
	}
	// Distinct, settled mtimes even for edits within one clock tick.
	mt := time.Now().Add(-time.Hour).Add(time.Duration(mtimeSeq.Add(1)) * time.Millisecond)
	os.Chtimes(p, mt, mt)
}

var mtimeSeq atomic.Int64

func (d *device) read(rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(d.dir, rel))
	return string(b), err == nil
}

// tree lists files ("path=content") and folders ("path/") under the device's folder.
func (d *device) tree() []string {
	var out []string
	filepath.WalkDir(d.dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || p == d.dir {
			return err
		}
		rel, _ := filepath.Rel(d.dir, p)
		if e.IsDir() {
			out = append(out, rel+"/")
		} else {
			b, _ := os.ReadFile(p)
			out = append(out, rel+"="+string(b))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func sameTrees(t *testing.T, a, b *device) {
	t.Helper()
	ta, tb := a.tree(), b.tree()
	if strings.Join(ta, "\n") != strings.Join(tb, "\n") {
		t.Fatalf("trees differ\n%s:\n  %s\n%s:\n  %s", a.name, strings.Join(ta, "\n  "), b.name, strings.Join(tb, "\n  "))
	}
}

// remoteName is a server folder unique to this test and run.
func remoteName(t *testing.T) string {
	if v, ok := remoteNames.Load(t); ok {
		return v.(string)
	}
	n := fmt.Sprintf("/%s-%d", strings.ReplaceAll(t.Name(), "/", "_"), runSeq.Add(1))
	remoteNames.Store(t, n)
	return n
}

var (
	remoteNames sync.Map
	runSeq      atomic.Int64
)

// pairOf returns two devices syncing the same new server folder, with
// desktop trash in a temp dir.
func pairOf(t *testing.T) (*device, *device) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := remoteName(t)
	return newDevice(t, "alpha", r), newDevice(t, "beta", r)
}

func trashCount(t *testing.T) []string {
	t.Helper()
	data := os.Getenv("XDG_DATA_HOME")
	entries, _ := os.ReadDir(filepath.Join(data, "Trash", "files"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// raiseJournalFloor sets the server's journal floor, as pruning would.
func raiseJournalFloor(floor int64) error {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(testserver.DataDir, "kumokeep.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec("UPDATE users SET journal_floor = ?", floor)
	return err
}

func testLogOut() io.Writer {
	if os.Getenv("KK_TEST_LOG") != "" {
		return os.Stderr
	}
	return io.Discard
}
