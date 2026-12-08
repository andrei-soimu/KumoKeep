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
	"path/filepath"
	"strings"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

// Commands talk to the daemon over the control socket when it runs (it
// owns the sign-in and the config), and do the work themselves otherwise.

// daemon connects to a running daemon, or returns nil.
func (e *env) daemon(ctx context.Context) *control.Client {
	c, err := control.Dial(ctx, e.paths.SocketFile())
	if err != nil {
		return nil
	}
	return c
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
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		return loginViaDaemon(ctx, c, server, *name, *noBrowser)
	}
	unlock, err := e.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if e.cfg.Server != "" {
		return errAlreadySignedIn
	}

	store := secrets.Open(e.paths, server)
	if !store.KeyringAvailable() {
		fmt.Fprintln(os.Stderr, i18n.T("warn_no_keyring", map[string]any{"Path": filepath.Join(e.paths.Config, "credentials")}))
	}
	c := api.New(server, store, "kumokeep-sync/"+version)
	dev, err := login.Login(ctx, c, login.Request{
		DeviceName: *name,
		Open:       func(u string) { showLoginURL(u, *noBrowser) },
		DoneTitle:  "KumoKeep",
		DoneText:   i18n.T("login_page_done"),
		DeniedText: i18n.T("login_page_denied"),
	})
	if err != nil {
		return err
	}
	if err := signedIn(e.paths, server, dev.ID, dev.Name); err != nil {
		return err
	}
	loginDone(e, server, dev.Name)
	return nil
}

func showLoginURL(u string, noBrowser bool) {
	if noBrowser {
		fmt.Println(i18n.T("login_visit"))
	} else {
		fmt.Println(i18n.T("login_waiting"))
	}
	fmt.Printf("\n  %s\n\n", u)
	if !noBrowser {
		if err := exec.Command("xdg-open", u).Start(); err != nil {
			fmt.Println(i18n.T("login_open_manually"))
		}
	}
}

func loginDone(e *env, server, device string) {
	fmt.Println(i18n.T("login_done", map[string]any{"Device": device, "Server": server}))
	if cfg, err := config.Load(e.paths); err == nil && len(cfg.Pairs) == 0 {
		fmt.Println(i18n.T("login_next_add"))
	}
}

// loginViaDaemon has the daemon sign in, and follows its status until the
// sign-in is approved, denied or times out.
func loginViaDaemon(ctx context.Context, c *control.Client, server, name string, noBrowser bool) error {
	var res control.LoginResult
	if err := c.Call(ctx, control.MethodLogin, control.LoginParams{Server: server, DeviceName: name}, &res); err != nil {
		return err
	}
	showLoginURL(res.URL, noBrowser)
	// Subscribed after the sign-in started, so the first status shows it.
	events, err := c.Subscribe(ctx)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			c.Call(context.Background(), control.MethodCancelLogin, nil, nil)
			return errLoginCancelled
		case st, ok := <-events:
			switch {
			case !ok:
				return control.ErrClosed
			case st.Login != nil && st.Login.Error != nil:
				return st.Login.Error
			case st.Login == nil && st.Server == server && st.State != control.StateSignedOut:
				e, err := load()
				if err != nil {
					return err
				}
				loginDone(e, server, st.DeviceName)
				return nil
			case st.Login == nil:
				return errLoginCancelled // cancelled from the app
			}
		}
	}
}

func cmdLogout(ctx context.Context) error {
	e, err := load()
	if err != nil {
		return err
	}
	server := e.cfg.Server
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		if err := c.Call(ctx, control.MethodLogout, nil, nil); err != nil {
			return err
		}
	} else {
		unlock, err := e.lock()
		if err != nil {
			return err
		}
		defer unlock()
		if server, err = signOut(ctx, e.paths); err != nil {
			return err
		}
	}
	fmt.Println(i18n.T("logout_done", map[string]any{"Server": server}))
	return nil
}

func cmdAdd(ctx context.Context, args []string) error {
	e, err := load()
	if err != nil {
		return err
	}
	c := e.daemon(ctx)
	if c != nil {
		defer c.Close()
	}
	if len(args) == 1 && args[0] == "--defaults" {
		var res control.AddDefaultsResult
		if c != nil {
			err = c.Call(ctx, control.MethodAddDefaults, nil, &res)
		} else {
			var added []config.Pair
			added, res.Skipped, err = addDefaults(e.paths)
			for _, p := range added {
				res.Added = append(res.Added, toControlPair(p))
			}
		}
		if err != nil {
			return err
		}
		for _, p := range res.Added {
			fmt.Println(i18n.T("pair_added", map[string]any{"Local": p.Local, "Remote": p.Remote, "ID": p.ID}))
		}
		for _, s := range res.Skipped {
			fmt.Println(i18n.T("pair_skipped", map[string]any{"Local": s.Local, "Reason": describe(s.Error)}))
		}
		return nil
	}
	if len(args) != 2 {
		return errUsage
	}
	var p control.Pair
	if c != nil {
		// The daemon may run in another directory: send an absolute path.
		local, err := filepath.Abs(args[0])
		if err != nil {
			return config.ErrBadLocal
		}
		err = c.Call(ctx, control.MethodAddPair, control.AddPairParams{Local: local, Remote: args[1]}, &p)
		if err != nil {
			return err
		}
	} else {
		cp, err := addPair(e.paths, args[0], args[1])
		if err != nil {
			return err
		}
		p = toControlPair(cp)
	}
	fmt.Println(i18n.T("pair_added", map[string]any{"Local": p.Local, "Remote": p.Remote, "ID": p.ID}))
	return nil
}

// pairArg makes a local folder argument absolute for the daemon; ids pass
// through.
func pairArg(e *env, arg string) string {
	for _, p := range e.cfg.Pairs {
		if p.ID == arg {
			return arg
		}
	}
	if abs, err := filepath.Abs(arg); err == nil {
		return abs
	}
	return arg
}

func cmdRemove(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errUsage
	}
	e, err := load()
	if err != nil {
		return err
	}
	var p control.Pair
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		if err := c.Call(ctx, control.MethodRemovePair, control.PairParams{ID: pairArg(e, args[0])}, &p); err != nil {
			return err
		}
	} else {
		db, err := e.openDB(ctx)
		if err != nil {
			return err
		}
		defer db.Close()
		cp, err := removePair(ctx, e.paths, db, args[0])
		if err != nil {
			return err
		}
		p = toControlPair(cp)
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
	var p control.Pair
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		if err := c.Call(ctx, control.MethodAllowDeletes, control.PairParams{ID: pairArg(e, args[0])}, &p); err != nil {
			return err
		}
	} else {
		db, err := e.openDB(ctx)
		if err != nil {
			return err
		}
		defer db.Close()
		cp, err := allowDeletes(ctx, e.paths, db, args[0])
		if err != nil {
			return err
		}
		p = toControlPair(cp)
	}
	fmt.Println(i18n.T("deletes_allowed", map[string]any{"Local": p.Local}))
	return nil
}

func cmdPause(ctx context.Context, paused bool) error {
	e, err := load()
	if err != nil {
		return err
	}
	method := control.MethodResume
	if paused {
		method = control.MethodPause
	}
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		err = c.Call(ctx, method, nil, nil)
	} else {
		_, err = setPaused(e.paths, paused)
	}
	if err != nil {
		return err
	}
	if paused {
		fmt.Println(i18n.T("paused_done"))
	} else {
		fmt.Println(i18n.T("resumed_done"))
	}
	return nil
}

// engine builds a sync engine for a one-off sync without the daemon.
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
	if len(e.cfg.Pairs) == 0 {
		fmt.Println(i18n.T("no_pairs"))
		return nil
	}
	var res control.SyncResult
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		if err := c.Call(ctx, control.MethodSync, control.SyncParams{Wait: true}, &res); err != nil {
			return err
		}
		if e, err = load(); err != nil { // pairs may have changed meanwhile
			return err
		}
	} else {
		if e.cfg.Paused {
			return errPaused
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
		results, err := eng.Pass(ctx)
		if err != nil {
			return err
		}
		res = toControlResults(e.cfg, results)
	}
	failed := false
	for _, r := range res.Pairs {
		p, err := e.cfg.Pair(r.ID)
		if err != nil {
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
