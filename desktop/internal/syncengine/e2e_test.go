package syncengine

// End-to-end tests: a real KumoKeep server (built from ../server), signed
// in through the real browser flow, with two "devices" syncing one folder.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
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
)

var srv struct {
	url     string
	dataDir string
	browser *http.Client // signed-in browser session
}

const testPassword = "a very good password"

func TestMain(m *testing.M) {
	code, err := runWithServer(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func runWithServer(m *testing.M) (int, error) {
	tmp, err := os.MkdirTemp("", "kumokeep-e2e-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "kumokeep")
	build := exec.Command("go", "build", "-o", bin, "./cmd/kumokeep")
	build.Dir = filepath.Join("..", "..", "..", "server")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		return 0, fmt.Errorf("building the server: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	addr := ln.Addr().String()
	ln.Close()
	srv.url, srv.dataDir = "http://"+addr, filepath.Join(tmp, "data")
	env := append(os.Environ(), "KUMOKEEP_DATA_DIR="+srv.dataDir, "KUMOKEEP_ADDR="+addr,
		"KUMOKEEP_BASE_URL="+srv.url, "KUMOKEEP_RESCAN_INTERVAL=0")

	create := exec.Command(bin, "admin", "create", "--username", "tester", "--email", "tester@example.com", "--role", "user")
	create.Env, create.Stdin = env, strings.NewReader(testPassword+"\n"+testPassword+"\n")
	if out, err := create.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("creating the user: %v: %s", err, out)
	}
	serve := exec.Command(bin, "serve")
	serve.Env = env
	var logs bytes.Buffer
	serve.Stdout, serve.Stderr = &logs, &logs
	if err := serve.Start(); err != nil {
		return 0, err
	}
	defer func() {
		serve.Process.Signal(os.Interrupt)
		serve.Wait()
	}()
	for i := 0; ; i++ {
		resp, err := http.Get(srv.url + "/api/v1/health")
		if err == nil {
			resp.Body.Close()
			break
		}
		if i > 100 {
			return 0, fmt.Errorf("server didn't start: %s", logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	jar, _ := cookiejar.New(nil)
	srv.browser = &http.Client{Jar: jar}
	resp, err := browserJSON("POST", "/api/v1/auth/login", map[string]string{"login": "tester", "password": testPassword})
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("browser login: %d", resp.StatusCode)
	}
	code := m.Run()
	if code != 0 {
		fmt.Fprintf(os.Stderr, "--- server log ---\n%s\n", lastLines(logs.String(), 40))
	}
	return code, nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func browserJSON(method, path string, body any) (*http.Response, error) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, srv.url+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", srv.url)
	return srv.browser.Do(req)
}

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
	cfg := &config.Config{Server: srv.url}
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
	c := api.New(srv.url, &memTokens{}, "kumokeep-sync-test")
	_, err := login.Login(context.Background(), c, login.Request{
		DeviceName: name,
		Timeout:    10 * time.Second,
		Open: func(approval string) {
			u, _ := url.Parse(approval)
			q := u.Query()
			resp, err := browserJSON("POST", "/api/v1/devices/authorize", map[string]any{
				"device_name": q.Get("device_name"), "device_kind": q.Get("device_kind"), "scopes": strings.Fields(q.Get("scope")),
				"redirect_uri": q.Get("redirect_uri"), "code_challenge": q.Get("code_challenge"),
				"code_challenge_method": q.Get("code_challenge_method"), "state": q.Get("state"), "approve": true,
			})
			if err != nil {
				t.Error(err)
				return
			}
			var out struct {
				RedirectURL string `json:"redirect_url"`
			}
			json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			go func() { // the browser following the redirect
				if r, err := http.Get(out.RedirectURL); err == nil {
					r.Body.Close()
				}
			}()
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
	db, err := sql.Open("sqlite", "file:"+filepath.Join(srv.dataDir, "kumokeep.db")+"?_pragma=busy_timeout(5000)")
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
