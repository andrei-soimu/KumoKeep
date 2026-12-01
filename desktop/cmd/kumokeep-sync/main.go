// Command kumokeep-sync is the KumoKeep sync client for Linux: a CLI for
// setup and status, and the daemon (run as a systemd user service) that
// keeps folder pairs in sync. See docs/ARCHITECTURE.md, "Desktop client".
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

var version = "dev"

// exitSignedOut tells systemd not to restart a daemon whose sign-in was
// revoked (RestartPreventExitStatus=3 in the unit).
const exitSignedOut = 3

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := dispatch(ctx, os.Args[1:])
	if err == nil {
		return
	}
	if errors.Is(err, errUsage) {
		fmt.Fprint(os.Stderr, i18n.T("usage"))
		os.Exit(2)
	}
	fmt.Fprintln(os.Stderr, i18n.T("error_prefix"), describe(err))
	if errors.Is(err, api.ErrSignedOut) {
		os.Exit(exitSignedOut)
	}
	os.Exit(1)
}

var errUsage = errors.New("usage")

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "login":
		return cmdLogin(ctx, args)
	case "logout":
		return cmdLogout(ctx)
	case "add":
		return cmdAdd(ctx, args)
	case "remove":
		return cmdRemove(ctx, args)
	case "status":
		return cmdStatus(ctx, os.Stdout)
	case "allow-deletes":
		return cmdAllowDeletes(ctx, args)
	case "sync":
		return cmdSync(ctx)
	case "run":
		return cmdRun(ctx)
	case "version":
		fmt.Println(version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(i18n.T("usage"))
		return nil
	}
	return errUsage
}

// describe turns known errors into translated messages.
func describe(err error) string {
	switch {
	case errors.Is(err, api.ErrSignedOut):
		return i18n.T("err_signed_out")
	case errors.Is(err, errNotSignedIn):
		return i18n.T("err_not_signed_in")
	case errors.Is(err, errLocked):
		return i18n.T("err_daemon_running")
	case errors.Is(err, config.ErrInvalidServer):
		return i18n.T("err_invalid_server")
	case errors.Is(err, config.ErrInsecureServer):
		return i18n.T("err_insecure_server")
	case errors.Is(err, config.ErrPairOverlap):
		return i18n.T("err_pair_overlap", map[string]any{"Detail": strings.TrimPrefix(err.Error(), config.ErrPairOverlap.Error()+": ")})
	case errors.Is(err, config.ErrPairNotFound):
		return i18n.T("err_pair_not_found")
	case errors.Is(err, config.ErrBadLocal):
		return i18n.T("err_bad_local")
	case errors.Is(err, config.ErrBadRemote):
		return i18n.T("err_bad_remote")
	case errors.Is(err, login.ErrDenied):
		return i18n.T("err_login_denied")
	case errors.Is(err, login.ErrTimeout):
		return i18n.T("err_login_timeout")
	case errors.Is(err, syncengine.ErrLocalMissing):
		return i18n.T("err_local_missing")
	case errors.Is(err, syncengine.ErrRemoteMissing):
		return i18n.T("err_remote_missing")
	}
	return err.Error()
}

// describeStatus translates a stored pair error.
func describeStatus(msg string) string {
	for _, e := range []error{syncengine.ErrLocalMissing, syncengine.ErrRemoteMissing, api.ErrSignedOut} {
		if msg == e.Error() {
			return describe(e)
		}
	}
	return msg
}

var (
	errNotSignedIn = errors.New("not signed in")
	errLocked      = errors.New("another kumokeep-sync is running")
)

// env is what most commands need.
type env struct {
	paths config.Paths
	cfg   *config.Config
}

func load() (*env, error) {
	p, err := config.DefaultPaths()
	if err != nil {
		return nil, err
	}
	if err := p.MkdirAll(); err != nil {
		return nil, err
	}
	cfg, err := config.Load(p)
	if err != nil {
		return nil, err
	}
	return &env{paths: p, cfg: cfg}, nil
}

// lock makes sure only one process talks to the server with this device's
// tokens: two refreshing at once would look like a stolen token and get the
// device revoked.
func (e *env) lock() (func(), error) {
	f, err := os.OpenFile(e.paths.LockFile(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errLocked
	}
	return func() { f.Close() }, nil
}

// daemonRunning reports whether another process holds the lock.
func (e *env) daemonRunning() bool {
	unlock, err := e.lock()
	if err != nil {
		return errors.Is(err, errLocked)
	}
	unlock()
	return false
}

func (e *env) openDB(ctx context.Context) (*state.DB, error) {
	return state.Open(ctx, e.paths.StateDB())
}

func (e *env) client() (*api.Client, *secrets.Store, error) {
	if e.cfg.Server == "" {
		return nil, nil, errNotSignedIn
	}
	store := secrets.Open(e.paths, e.cfg.Server)
	return api.New(e.cfg.Server, store, "kumokeep-sync/"+version), store, nil
}

func cmdLogin(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host, _ := os.Hostname()
	name := fs.String("name", host, "")
	noBrowser := fs.Bool("no-browser", false, "")
	if err := fs.Parse(reorder(args)); err != nil || fs.NArg() != 1 {
		return errUsage
	}
	server, err := config.ParseServer(fs.Arg(0))
	if err != nil {
		return err
	}
	e, err := load()
	if err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()

	store := secrets.Open(e.paths, server)
	if store.UsingFile {
		fmt.Fprintln(os.Stderr, i18n.T("warn_no_keyring", map[string]any{"Path": filepath.Join(e.paths.Config, "credentials")}))
	}
	c := api.New(server, store, "kumokeep-sync/"+version)
	if *noBrowser {
		fmt.Println(i18n.T("login_visit"))
	} else {
		fmt.Println(i18n.T("login_waiting"))
	}
	dev, err := login.Login(ctx, c, login.Request{
		DeviceName: *name,
		Open: func(u string) {
			fmt.Printf("\n  %s\n\n", u)
			if !*noBrowser {
				if err := exec.Command("xdg-open", u).Start(); err != nil {
					fmt.Println(i18n.T("login_open_manually"))
				}
			}
		},
		DoneTitle:  "KumoKeep",
		DoneText:   i18n.T("login_page_done"),
		DeniedText: i18n.T("login_page_denied"),
	})
	if err != nil {
		return err
	}
	if e.cfg.Server != "" && e.cfg.Server != server {
		secrets.Open(e.paths, e.cfg.Server).Delete()
	}
	e.cfg.Server, e.cfg.DeviceID, e.cfg.DeviceName = server, dev.ID, dev.Name
	if err := e.cfg.Save(e.paths); err != nil {
		return err
	}
	fmt.Println(i18n.T("login_done", map[string]any{"Device": dev.Name, "Server": server}))
	if len(e.cfg.Pairs) == 0 {
		fmt.Println(i18n.T("login_next_add"))
	}
	return nil
}

// reorder moves flags before positional arguments, so
// "login example.com --name laptop" works like the flag package expects.
func reorder(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && a != "--no-browser" && a != "-no-browser" && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

func cmdLogout(ctx context.Context) error {
	e, err := load()
	if err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if e.cfg.Server == "" {
		return errNotSignedIn
	}
	if err := secrets.Open(e.paths, e.cfg.Server).Delete(); err != nil {
		return err
	}
	server := e.cfg.Server
	e.cfg.Server, e.cfg.DeviceID, e.cfg.DeviceName = "", "", ""
	if err := e.cfg.Save(e.paths); err != nil {
		return err
	}
	fmt.Println(i18n.T("logout_done", map[string]any{"Server": server}))
	return nil
}

func cmdAdd(ctx context.Context, args []string) error {
	e, err := load()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "--defaults" {
		return addDefaults(e)
	}
	if len(args) != 2 {
		return errUsage
	}
	p, err := e.cfg.NewPair(args[0], args[1])
	if err != nil {
		return err
	}
	e.cfg.Pairs = append(e.cfg.Pairs, p)
	if err := e.cfg.Save(e.paths); err != nil {
		return err
	}
	fmt.Println(i18n.T("pair_added", map[string]any{"Local": p.Local, "Remote": p.Remote, "ID": p.ID}))
	return nil
}

// addDefaults sets up the suggested pairs: files, notes and photos.
func addDefaults(e *env) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	pictures := filepath.Join(home, "Pictures")
	if out, err := exec.Command("xdg-user-dir", "PICTURES").Output(); err == nil && strings.TrimSpace(string(out)) != home {
		pictures = strings.TrimSpace(string(out))
	}
	defaults := []struct{ local, remote string }{
		{filepath.Join(home, "KumoKeep"), "/"},
		{filepath.Join(home, "Notes"), "/Notes"},
		{filepath.Join(pictures, "KumoKeep"), "/Photos"},
	}
	for _, d := range defaults {
		if err := os.MkdirAll(d.local, 0o755); err != nil {
			return err
		}
		p, err := e.cfg.NewPair(d.local, d.remote)
		if err != nil {
			fmt.Println(i18n.T("pair_skipped", map[string]any{"Local": d.local, "Reason": describe(err)}))
			continue
		}
		e.cfg.Pairs = append(e.cfg.Pairs, p)
		fmt.Println(i18n.T("pair_added", map[string]any{"Local": p.Local, "Remote": p.Remote, "ID": p.ID}))
	}
	return e.cfg.Save(e.paths)
}

func cmdRemove(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	e, err := load()
	if err != nil {
		return err
	}
	p, err := e.cfg.Pair(args[0])
	if err != nil {
		return err
	}
	kept := e.cfg.Pairs[:0]
	for _, q := range e.cfg.Pairs {
		if q.ID != p.ID {
			kept = append(kept, q)
		}
	}
	e.cfg.Pairs = kept
	if err := e.cfg.Save(e.paths); err != nil {
		return err
	}
	db, err := e.openDB(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.ForgetPair(ctx, p.ID); err != nil {
		return err
	}
	fmt.Println(i18n.T("pair_removed", map[string]any{"Local": p.Local, "Remote": p.Remote}))
	return nil
}

func cmdAllowDeletes(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	e, err := load()
	if err != nil {
		return err
	}
	p, err := e.cfg.Pair(args[0])
	if err != nil {
		return err
	}
	db, err := e.openDB(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.AllowDeletes(ctx, p.ID); err != nil {
		return err
	}
	fmt.Println(i18n.T("deletes_allowed", map[string]any{"Local": p.Local}))
	return nil
}

// engine builds a sync engine for sync and run.
func (e *env) engine(ctx context.Context, log *slog.Logger) (*syncengine.Engine, *state.DB, error) {
	c, _, err := e.client()
	if err != nil {
		return nil, nil, err
	}
	db, err := e.openDB(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := db.ResetForAccount(ctx, e.cfg.Server+" "+e.cfg.DeviceID); err != nil {
		db.Close()
		return nil, nil, err
	}
	host, _ := os.Hostname()
	return &syncengine.Engine{API: c, DB: db, Config: e.cfg, Host: host, Log: log, Workers: 4}, db, nil
}

func cmdSync(ctx context.Context) error {
	e, err := load()
	if err != nil {
		return err
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	eng, db, err := e.engine(ctx, log)
	if err != nil {
		return err
	}
	defer db.Close()
	if len(e.cfg.Pairs) == 0 {
		fmt.Println(i18n.T("no_pairs"))
		return nil
	}
	results, err := eng.Pass(ctx)
	if err != nil {
		return err
	}
	failed := false
	for _, p := range e.cfg.Pairs {
		r := results[p.ID]
		if r == nil {
			continue
		}
		printResult(os.Stdout, p, r)
		failed = failed || len(r.Errors) > 0
	}
	if failed {
		return errors.New(i18n.T("sync_had_errors"))
	}
	return nil
}

func printResult(w io.Writer, p config.Pair, r *syncengine.PairResult) {
	fmt.Fprintf(w, "%s ↔ %s\n", tildify(p.Local), p.Remote)
	switch {
	case r.Held:
		fmt.Fprintln(w, "  "+i18n.T("result_held", map[string]any{"ID": p.ID}))
	case !r.Changed() && len(r.Errors) == 0:
		fmt.Fprintln(w, "  "+i18n.T("result_up_to_date"))
	default:
		fmt.Fprintln(w, "  "+i18n.T("result_summary", map[string]any{
			"Up": r.Uploaded, "Down": r.Downloaded, "Moved": r.Moved,
			"DelLocal": r.DeletedLocal, "DelRemote": r.DeletedRemote,
		}))
	}
	if r.Conflicts > 0 {
		fmt.Fprintln(w, "  "+i18n.T("result_conflicts", map[string]any{"Count": r.Conflicts}))
	}
	for _, msg := range r.Errors {
		fmt.Fprintln(w, "  ! "+describeStatus(msg))
	}
	for _, msg := range r.Warnings {
		fmt.Fprintln(w, "  ~ "+msg)
	}
}

func tildify(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
