package main

// End-to-end test of the daemon and its control socket, against a real
// server (internal/testserver).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/testserver"
)

func TestMain(m *testing.M) { testserver.Main(m) }

// startDaemon runs "kumokeep-sync run" in this process with its own XDG
// folders, and connects to its socket.
func startDaemon(t *testing.T) (*control.Client, config.Paths) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(dir, "run"))
	t.Setenv("KUMOKEEP_SYNC_CREDENTIALS", "file")
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cmdRun(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("daemon: %v", err)
		}
	})
	for i := 0; ; i++ {
		c, err := control.Dial(context.Background(), paths.SocketFile())
		if err == nil {
			t.Cleanup(func() { c.Close() })
			return c, paths
		}
		if i > 100 {
			t.Fatalf("daemon socket: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitFor reads status events until ok returns true.
func waitFor(t *testing.T, events <-chan control.Status, what string, ok func(control.Status) bool) control.Status {
	t.Helper()
	timeout := time.After(15 * time.Second)
	var last control.Status
	for {
		select {
		case st, open := <-events:
			if !open {
				t.Fatalf("waiting for %s: connection closed", what)
			}
			if ok(st) {
				return st
			}
			last = st
		case <-timeout:
			t.Fatalf("waiting for %s; last status: %+v", what, last)
		}
	}
}

func code(err error) string {
	var ce *control.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return fmt.Sprint(err)
}

func call(t *testing.T, c *control.Client, method string, params, out any) {
	t.Helper()
	if err := c.Call(context.Background(), method, params, out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

func signIn(t *testing.T, c *control.Client, events <-chan control.Status, approve bool) {
	t.Helper()
	var res control.LoginResult
	call(t, c, control.MethodLogin, control.LoginParams{Server: testserver.URL, DeviceName: "daemon-test"}, &res)
	if !strings.Contains(res.URL, "/devices/authorize") {
		t.Fatalf("approval URL: %q", res.URL)
	}
	waitFor(t, events, "login in status", func(st control.Status) bool { return st.Login != nil && st.Login.URL == res.URL })
	if err := testserver.Approve(res.URL, approve); err != nil {
		t.Fatal(err)
	}
}

func TestDaemon(t *testing.T) {
	ctx := context.Background()
	c, paths := startDaemon(t)
	events, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, events, "first status", func(control.Status) bool { return true })
	if st.State != control.StateSignedOut || st.Error != nil {
		t.Fatalf("fresh daemon: %+v", st)
	}

	// Only one daemon at a time.
	if err := cmdRun(ctx); !errors.Is(err, errLocked) {
		t.Fatalf("second daemon: %v", err)
	}
	if err := c.Call(ctx, control.MethodSync, control.SyncParams{Wait: true}, nil); code(err) != control.CodeNotSignedIn {
		t.Fatalf("sync signed out: %v", err)
	}
	if err := c.Call(ctx, control.MethodLogin, control.LoginParams{Server: "ftp://x"}, nil); code(err) != control.CodeInvalidServer {
		t.Fatalf("bad server: %v", err)
	}

	// A denied sign-in shows in the status.
	signIn(t, c, events, false)
	st = waitFor(t, events, "denied", func(st control.Status) bool { return st.Login != nil && st.Login.Error != nil })
	if st.Login.Error.Code != control.CodeLoginDenied {
		t.Fatalf("denied: %+v", st.Login.Error)
	}

	signIn(t, c, events, true)
	st = waitFor(t, events, "signed in", func(st control.Status) bool { return st.Login == nil && st.State == control.StateIdle })
	if st.Server != testserver.URL || st.DeviceName != "daemon-test" || !st.TokensInFile {
		t.Fatalf("signed in: %+v", st)
	}
	if err := c.Call(ctx, control.MethodLogin, control.LoginParams{Server: testserver.URL}, nil); code(err) != control.CodeAlreadySignedIn {
		t.Fatalf("second login: %v", err)
	}

	// Add a pair; a pass uploads what's in it.
	local := filepath.Join(t.TempDir(), "Docs")
	os.MkdirAll(local, 0o755)
	writeOld(t, filepath.Join(local, "a.txt"), "hello")
	remote := fmt.Sprintf("/daemon-%d", time.Now().UnixNano())
	var pair control.Pair
	call(t, c, control.MethodAddPair, control.AddPairParams{Local: local, Remote: remote}, &pair)
	if err := c.Call(ctx, control.MethodAddPair, control.AddPairParams{Local: local, Remote: "/other"}, nil); code(err) != control.CodePairOverlap {
		t.Fatalf("overlap: %v", err)
	}
	var res control.SyncResult
	call(t, c, control.MethodSync, control.SyncParams{Wait: true}, &res)
	// Adding the pair already started a pass, which may have uploaded the
	// file before this one.
	if len(res.Pairs) != 1 || res.Pairs[0].ID != pair.ID || len(res.Pairs[0].Errors) > 0 {
		t.Fatalf("sync: %+v", res)
	}
	st = waitFor(t, events, "activity", func(st control.Status) bool {
		return len(st.Activity) > 0 && st.State == control.StateIdle && len(st.Pairs) == 1 && !st.Pairs[0].LastSync.IsZero()
	})
	if a := st.Activity[0]; a.Kind != "upload" || a.Path != filepath.Join(local, "a.txt") || a.Pair != pair.ID {
		t.Fatalf("activity: %+v", st.Activity)
	}
	var folders []string
	call(t, c, control.MethodRemoteFolders, nil, &folders)
	if !contains(folders, remote) {
		t.Fatalf("remote folders %v lack %s", folders, remote)
	}

	// The CLI goes through the daemon.
	var out bytes.Buffer
	if err := cmdStatus(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), pair.ID) || !strings.Contains(out.String(), "running") {
		t.Fatalf("status output:\n%s", out.String())
	}
	if err := cmdSync(ctx); err != nil {
		t.Fatalf("cmdSync: %v", err)
	}

	// Pause stops syncing until resumed, and survives a restart (config).
	call(t, c, control.MethodPause, nil, nil)
	waitFor(t, events, "paused", func(st control.Status) bool { return st.State == control.StatePaused })
	if err := c.Call(ctx, control.MethodSync, control.SyncParams{Wait: true}, nil); code(err) != control.CodePaused {
		t.Fatalf("sync paused: %v", err)
	}
	if cfg, _ := config.Load(paths); !cfg.Paused {
		t.Fatal("pause not saved")
	}
	call(t, c, control.MethodResume, nil, nil)
	waitFor(t, events, "resumed", func(st control.Status) bool { return st.State == control.StateIdle })

	// Removing the pair keeps the files.
	call(t, c, control.MethodRemovePair, control.PairParams{ID: local}, nil)
	waitFor(t, events, "pair removed", func(st control.Status) bool { return len(st.Pairs) == 0 })
	if _, err := os.Stat(filepath.Join(local, "a.txt")); err != nil {
		t.Fatal(err)
	}

	// Revoking the device on the server: the daemon keeps running, signed
	// out, and accepts a new sign-in.
	cfg, _ := config.Load(paths)
	resp, err := testserver.Browser("DELETE", "/api/v1/devices/"+cfg.DeviceID, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke: %d", resp.StatusCode)
	}
	c.Call(ctx, control.MethodSync, control.SyncParams{Wait: true}, nil)
	st = waitFor(t, events, "revoked", func(st control.Status) bool { return st.State == control.StateSignedOut })
	if st.Error == nil || st.Error.Code != control.CodeSignedOut {
		t.Fatalf("revoked: %+v", st)
	}
	signIn(t, c, events, true)
	waitFor(t, events, "signed in again", func(st control.Status) bool { return st.Login == nil && st.State == control.StateIdle })

	call(t, c, control.MethodLogout, nil, nil)
	st = waitFor(t, events, "signed out", func(st control.Status) bool { return st.State == control.StateSignedOut })
	if st.Server != "" || st.Error != nil {
		t.Fatalf("logout: %+v", st)
	}
	// Signing out revoked the device on the server too.
	resp, err = testserver.Browser("GET", "/api/v1/devices", nil)
	if err != nil {
		t.Fatal(err)
	}
	var list bytes.Buffer
	list.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(list.String(), "[") {
		t.Fatalf("devices: %d %s", resp.StatusCode, list.String())
	}
	if strings.Contains(list.String(), `"daemon-test"`) {
		t.Fatalf("device still listed after sign-out: %s", list.String())
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// writeOld writes a file with an mtime in the past, so the busy-file rule
// doesn't hold it back.
func writeOld(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(name, old, old)
}
