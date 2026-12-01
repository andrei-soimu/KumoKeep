// Package testserver runs a real KumoKeep server (built from ../server) for
// end-to-end tests, with a user "tester" signed in on a browser session
// that can approve device sign-ins. Only tests import it.
package testserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var (
	// URL is the server's address, DataDir its data directory.
	URL, DataDir string
	browser      *http.Client
)

const password = "a very good password"

// Main builds and starts the server, runs the tests and stops it. Call it
// from TestMain.
func Main(m *testing.M) {
	code, err := run(m)
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e setup:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run(m *testing.M) (int, error) {
	tmp, err := os.MkdirTemp("", "kumokeep-e2e-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	_, here, _, _ := runtime.Caller(0)
	bin := filepath.Join(tmp, "kumokeep")
	build := exec.Command("go", "build", "-o", bin, "./cmd/kumokeep")
	build.Dir = filepath.Join(filepath.Dir(here), "..", "..", "..", "server")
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
	URL, DataDir = "http://"+addr, filepath.Join(tmp, "data")
	env := append(os.Environ(), "KUMOKEEP_DATA_DIR="+DataDir, "KUMOKEEP_ADDR="+addr,
		"KUMOKEEP_BASE_URL="+URL, "KUMOKEEP_RESCAN_INTERVAL=0")

	create := exec.Command(bin, "admin", "create", "--username", "tester", "--email", "tester@example.com", "--role", "user")
	create.Env, create.Stdin = env, strings.NewReader(password+"\n"+password+"\n")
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
		resp, err := http.Get(URL + "/api/v1/health")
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
	browser = &http.Client{Jar: jar}
	resp, err := Browser("POST", "/api/v1/auth/login", map[string]string{"login": "tester", "password": password})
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

// Browser sends a JSON request from the signed-in browser session.
func Browser(method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", URL)
	return browser.Do(req)
}

// Approve does what the user does on the approval page: approve (or deny)
// the device sign-in at approvalURL, then follow the redirect back to the
// client's loopback listener.
func Approve(approvalURL string, approve bool) error {
	u, err := url.Parse(approvalURL)
	if err != nil {
		return err
	}
	q := u.Query()
	resp, err := Browser("POST", "/api/v1/devices/authorize", map[string]any{
		"device_name": q.Get("device_name"), "device_kind": q.Get("device_kind"), "scopes": strings.Fields(q.Get("scope")),
		"redirect_uri": q.Get("redirect_uri"), "code_challenge": q.Get("code_challenge"),
		"code_challenge_method": q.Get("code_challenge_method"), "state": q.Get("state"), "approve": approve,
	})
	if err != nil {
		return err
	}
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("authorize: %d: %w", resp.StatusCode, err)
	}
	go func() { // the browser following the redirect
		if r, err := http.Get(out.RedirectURL); err == nil {
			r.Body.Close()
		}
	}()
	return nil
}
