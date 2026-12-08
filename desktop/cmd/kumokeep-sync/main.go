// Command kumokeep-sync is the KumoKeep sync client for Linux: a CLI for
// setup and status, and the daemon (run as a systemd user service) that
// keeps folder pairs in sync. See docs/ARCHITECTURE.md, "Desktop client".
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

var version = "dev"

// exitSignedOut tells scripts that this computer was signed out (sync,
// for example). The daemon doesn't exit for it: it waits for a new sign-in.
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
	if errors.Is(fromControl(err), api.ErrSignedOut) {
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
	case "pause":
		return cmdPause(ctx, true)
	case "resume":
		return cmdPause(ctx, false)
	case "sync":
		return cmdSync(ctx)
	case "run":
		return cmdRun(ctx)
	case "vault":
		return cmdVault(ctx, args)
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
	var ce *control.Error
	if errors.As(err, &ce) && ce.Code == control.CodeOffline {
		return i18n.T("err_offline", map[string]any{"Detail": ce.Message})
	}
	err = fromControl(err)
	switch {
	case errors.Is(err, api.ErrSignedOut):
		return i18n.T("err_signed_out")
	case errors.Is(err, secrets.ErrKeyringUnavailable):
		return i18n.T("err_keyring_locked")
	case errors.Is(err, errNotSignedIn):
		return i18n.T("err_not_signed_in")
	case errors.Is(err, errAlreadySignedIn):
		return i18n.T("err_already_signed_in")
	case errors.Is(err, errPaused):
		return i18n.T("err_paused")
	case errors.Is(err, errLoginCancelled):
		return i18n.T("err_login_cancelled")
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
	case errors.Is(err, errVaultNotAllowed):
		return i18n.T("err_vault_not_allowed")
	case errors.Is(err, errVaultNoAccount):
		return i18n.T("err_vault_no_account")
	case errors.Is(err, errWrongPassword):
		return i18n.T("err_wrong_password")
	case errors.Is(err, errVaultFormat):
		return i18n.T("err_vault_format")
	case errors.Is(err, errPasswordsDiffer):
		return i18n.T("err_passwords_differ")
	case errors.Is(err, errFileExists):
		return i18n.T("err_file_exists", map[string]any{"Path": strings.TrimPrefix(err.Error(), errFileExists.Error()+": ")})
	case errors.Is(err, errNoBackups):
		return i18n.T("vault_none")
	}
	return err.Error()
}

// describeStatus translates a pair error.
func describeStatus(e *control.Error) string {
	if e.Code == control.CodeSyncFailed {
		return e.Message
	}
	return describe(e)
}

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

func printResult(w io.Writer, p config.Pair, r control.PairResult) {
	fmt.Fprintf(w, "%s ↔ %s\n", tildify(p.Local), p.Remote)
	switch {
	case r.Held:
		fmt.Fprintln(w, "  "+i18n.T("result_held", map[string]any{"ID": p.ID}))
	case r.Uploaded+r.Downloaded+r.Moved+r.Conflicts+r.DeletedLocal+r.DeletedRemote == 0 && len(r.Errors) == 0:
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
		fmt.Fprintln(w, "  ! "+describeStatus(pairError(msg)))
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
