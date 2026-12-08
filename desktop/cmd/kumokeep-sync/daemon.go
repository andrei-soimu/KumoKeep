package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/ignore"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/login"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

const (
	// rescanEvery catches anything inotify missed (events can be dropped).
	rescanEvery = 15 * time.Minute
	// rescanNoWatch is used when inotify watches ran out.
	rescanNoWatch = time.Minute
	// debounce groups a burst of local changes into one pass.
	debounce = 2 * time.Second
	// offlineRetry: the server couldn't be reached.
	offlineRetry = 30 * time.Second
	// keyringRetry: the keyring isn't unlocked yet (just after login).
	keyringRetry = 5 * time.Second
	// broadcastEvery limits status events while a pass makes many changes.
	broadcastEvery = 250 * time.Millisecond
	// keepActivity is how many recent changes the status lists.
	keepActivity = 100
)

// cmdRun is the daemon. It serves the control socket (for the CLI and the
// desktop app) and, while signed in, syncs at start, on local changes
// (inotify), on server changes (event stream), every 15 minutes, and again
// shortly after a pass that left something busy. Signed out, it waits for a
// sign-in through the socket.
func cmdRun(ctx context.Context) error {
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
	db, err := e.openDB(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	host, _ := os.Hostname()

	d := &daemon{
		ctx: ctx, paths: e.paths, cfg: e.cfg, db: db, log: log, host: host,
		wake: make(chan struct{}, 1), dirty: make(chan struct{}, 1), engChanged: make(chan struct{}),
	}
	if e.cfg.Server != "" {
		if err := d.startEngine(ctx); err != nil {
			return err
		}
	}
	ln, err := control.Listen(e.paths.SocketFile())
	if err != nil {
		return err
	}
	defer os.Remove(e.paths.SocketFile())
	d.srv = control.NewServer(d.handle)
	d.srv.OnSubscribe = d.notify
	go func() {
		if err := d.srv.Serve(ctx, ln); err != nil {
			log.Error("control socket failed", "err", err)
		}
	}()
	go d.broadcaster(ctx)

	log.Info("kumokeep-sync started", "version", version, "server", e.cfg.Server, "pairs", len(e.cfg.Pairs))
	if d.watcher, err = fsnotify.NewWatcher(); err != nil {
		log.Warn("file watching unavailable; checking every minute instead", "err", err)
	} else {
		defer d.watcher.Close()
		go d.watchLoop(ctx)
	}
	go d.eventLoop(ctx)
	go d.vaultLoop(ctx)
	return d.loop(ctx)
}

type daemon struct {
	ctx   context.Context // the daemon's lifetime
	paths config.Paths
	db    *state.DB
	log   *slog.Logger
	host  string
	srv   *control.Server

	wake  chan struct{} // run a pass
	dirty chan struct{} // broadcast the status

	// passMu is held during a pass, and by changes that can't overlap one
	// (removing a pair, signing in or out).
	passMu sync.Mutex

	mu           sync.Mutex
	cfg          *config.Config
	eng          *syncengine.Engine // nil while signed out
	engChanged   chan struct{}      // closed when eng changes
	store        *secrets.Store     // the engine's tokens
	revoked      bool               // the server signed this device out
	syncing      bool
	cancelPass   context.CancelFunc
	offline      *control.Error
	lastPass     time.Time
	login        *loginRun
	activity     []control.Activity // newest last
	waiting      []chan passOutcome // want a pass that starts later
	vaultBacking bool               // a vault backup is running
	vaultErr     *control.Error     // the last vault backup failed

	vaultMu sync.Mutex // one vault backup or restore at a time

	watcher *fsnotify.Watcher
	noWatch bool // only touched by the loop goroutine
}

type passOutcome struct {
	res control.SyncResult
	err error
}

type loginRun struct {
	server string
	url    string
	err    *control.Error
	cancel context.CancelFunc
}

func (d *daemon) trigger() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *daemon) notify() {
	select {
	case d.dirty <- struct{}{}:
	default:
	}
}

// broadcaster sends status events; it is their only sender, so they
// arrive in order.
func (d *daemon) broadcaster(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.dirty:
		}
		if st, err := d.status(ctx); err == nil {
			d.srv.Broadcast(st)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(broadcastEvery):
		}
	}
}

// startEngine builds the engine for the signed-in account. The caller holds
// passMu, or no pass can run yet.
func (d *daemon) startEngine(ctx context.Context) error {
	d.mu.Lock()
	cfg := d.cfg
	d.mu.Unlock()
	store := secrets.Open(d.paths, cfg.Server)
	c := api.New(cfg.Server, store, "kumokeep-sync/"+version)
	if err := d.db.ResetForAccount(ctx, cfg.Server+" "+cfg.DeviceID); err != nil {
		return err
	}
	eng := &syncengine.Engine{API: c, DB: d.db, Config: cfg, Host: d.host, Log: d.log, Workers: 4, OnOp: d.onOp}
	d.mu.Lock()
	d.setEngine(eng)
	d.store = store
	d.mu.Unlock()
	return nil
}

// updateCfg changes the in-memory config. It is copied, never changed in
// place: the engine and status readers use it without the lock.
func (d *daemon) updateCfg(f func(*config.Config)) {
	d.mu.Lock()
	c := *d.cfg
	f(&c)
	d.cfg = &c
	d.mu.Unlock()
}

// setEngine swaps the engine; d.mu is held.
func (d *daemon) setEngine(eng *syncengine.Engine) {
	d.eng, d.revoked, d.offline, d.vaultErr = eng, false, nil, nil
	close(d.engChanged)
	d.engChanged = make(chan struct{})
}

// stopPass cancels a running pass and waits for it to end; the caller must
// then release passMu.
func (d *daemon) stopPass() {
	d.mu.Lock()
	if d.cancelPass != nil {
		d.cancelPass()
	}
	d.mu.Unlock()
	d.passMu.Lock()
}

func (d *daemon) loop(ctx context.Context) error {
	retry := time.NewTimer(0) // first pass right away
	defer retry.Stop()
	for {
		interval := rescanEvery
		if d.noWatch || d.watcher == nil {
			interval = rescanNoWatch
		}
		periodic := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			periodic.Stop()
			return nil
		case <-d.wake:
		case <-retry.C:
		case <-periodic.C:
		}
		periodic.Stop()

		switch again, err := d.pass(ctx); {
		case errors.Is(err, api.ErrSignedOut):
		case errors.Is(err, secrets.ErrKeyringUnavailable):
			retry.Reset(keyringRetry)
		case err != nil:
			retry.Reset(offlineRetry)
		case again:
			retry.Reset(syncengine.DefaultSettle + time.Second)
		}
	}
}

// pass syncs once with the current config and re-arms the watches. It
// reports whether to pass again soon.
func (d *daemon) pass(ctx context.Context) (bool, error) {
	d.passMu.Lock()
	defer d.passMu.Unlock()

	d.mu.Lock()
	if cfg, err := config.Load(d.paths); err == nil {
		// The file may have been edited by hand; sign-in details only
		// change through the daemon.
		cfg.Server, cfg.DeviceID, cfg.DeviceName = d.cfg.Server, d.cfg.DeviceID, d.cfg.DeviceName
		d.cfg = cfg
	}
	cfg, eng := d.cfg, d.eng
	waiters := d.waiting
	d.waiting = nil
	if eng == nil || cfg.Paused {
		d.mu.Unlock()
		err := errNotSignedIn
		if eng != nil {
			err = errPaused
		}
		for _, w := range waiters {
			w <- passOutcome{err: err}
		}
		d.rewatch()
		return false, nil
	}
	pctx, cancel := context.WithCancel(ctx)
	d.cancelPass, d.syncing = cancel, true
	eng.Config = cfg
	d.mu.Unlock()
	d.notify()

	start := time.Now()
	results, err := eng.Pass(pctx)
	cancel()

	d.mu.Lock()
	d.syncing, d.cancelPass = false, nil
	again := false
	switch {
	case err == nil:
		d.offline, d.lastPass = nil, time.Now()
	case errors.Is(err, api.ErrSignedOut):
		d.log.Error("this device was signed out (revoked on the Devices page, or unused for 30 days); waiting for a new sign-in")
		d.setEngine(nil)
		d.revoked = true
	case errors.Is(err, secrets.ErrKeyringUnavailable):
		// Usually right after login, before the desktop has unlocked it.
		d.log.Info("waiting for the system keyring", "err", err)
		d.offline = &control.Error{Code: control.CodeKeyringLocked, Message: err.Error()}
	case pctx.Err() != nil && ctx.Err() == nil:
		// Stopped for a change (pause, removed pair, sign-out): whoever
		// waited gets the next pass.
		d.waiting = append(waiters, d.waiting...)
		waiters, err, again = nil, nil, true
	case ctx.Err() == nil:
		d.log.Warn("sync pass failed", "err", err)
		d.offline = &control.Error{Code: control.CodeOffline, Message: err.Error()}
	}
	d.mu.Unlock()
	d.notify()

	out := passOutcome{err: err}
	if err == nil {
		out.res = toControlResults(cfg, results)
	}
	for _, w := range waiters {
		w <- out
	}
	for id, r := range results {
		if r.Changed() || len(r.Errors) > 0 || r.Held {
			d.log.Info("pass", "pair", id, "up", r.Uploaded, "down", r.Downloaded, "moved", r.Moved,
				"deleted_local", r.DeletedLocal, "deleted_remote", r.DeletedRemote, "conflicts", r.Conflicts,
				"errors", len(r.Errors), "held", r.Held, "took", time.Since(start).Round(time.Millisecond).String())
		}
		again = again || r.Retry
	}
	d.rewatch()
	return again, err
}

// onOp records a change for the activity list.
func (d *daemon) onOp(op syncengine.Op) {
	d.mu.Lock()
	var local string
	for _, p := range d.cfg.Pairs {
		if p.ID == op.Pair {
			local = p.Local
		}
	}
	a := control.Activity{Time: time.Now(), Pair: op.Pair, Kind: op.Kind, Path: filepath.Join(local, filepath.FromSlash(op.Path))}
	if op.From != "" {
		a.From = filepath.Join(local, filepath.FromSlash(op.From))
	}
	if op.Err != nil {
		a.Error = op.Err.Error()
	}
	d.activity = append(d.activity, a)
	if len(d.activity) > keepActivity {
		d.activity = d.activity[len(d.activity)-keepActivity:]
	}
	d.mu.Unlock()
	d.notify()
}

func (d *daemon) status(ctx context.Context) (control.Status, error) {
	d.mu.Lock()
	cfg := d.cfg
	st := control.Status{
		Version: version, Server: cfg.Server, DeviceName: cfg.DeviceName,
		TokensInFile: d.eng != nil && d.store.UsingFile(), LastPass: d.lastPass,
		Activity: make([]control.Activity, 0, len(d.activity)),
	}
	for i := len(d.activity) - 1; i >= 0; i-- {
		st.Activity = append(st.Activity, d.activity[i])
	}
	switch {
	case d.eng == nil:
		st.State = control.StateSignedOut
		if d.revoked {
			st.Error = toControl(api.ErrSignedOut)
		}
	case cfg.Paused:
		st.State = control.StatePaused
	case d.syncing:
		st.State = control.StateSyncing
	case d.offline != nil:
		st.State, st.Error = control.StateOffline, d.offline
	default:
		st.State = control.StateIdle
	}
	if l := d.login; l != nil {
		st.Login = &control.Login{Server: l.server, URL: l.url, Error: l.err}
	}
	if d.eng != nil {
		st.Vault = d.vaultStatus()
	}
	d.mu.Unlock()

	pairs, err := pairStatuses(ctx, d.db, cfg)
	if err != nil {
		return control.Status{}, err
	}
	st.Pairs = pairs
	return st, nil
}

// handle answers control socket requests.
func (d *daemon) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	res, err := d.handle1(ctx, method, params)
	if err != nil {
		return nil, toControl(err)
	}
	return res, nil
}

func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(params, &v); err != nil {
		return v, &control.Error{Code: control.CodeBadRequest, Message: err.Error()}
	}
	return v, nil
}

func (d *daemon) handle1(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case control.MethodStatus:
		return d.status(ctx)

	case control.MethodSync:
		p, err := decode[control.SyncParams](params)
		if err != nil {
			return nil, err
		}
		return d.syncNow(ctx, p.Wait)

	case control.MethodPause, control.MethodResume:
		paused := method == control.MethodPause
		if paused {
			d.stopPass()
		} else {
			d.passMu.Lock()
		}
		cfg, err := setPaused(d.paths, paused)
		if err == nil {
			d.updateCfg(func(c *config.Config) { c.Paused = cfg.Paused })
		}
		d.passMu.Unlock()
		if err != nil {
			return nil, err
		}
		d.trigger() // resume syncs; pause fails waiting sync requests
		d.notify()
		return d.status(ctx)

	case control.MethodLogin:
		p, err := decode[control.LoginParams](params)
		if err != nil {
			return nil, err
		}
		return d.startLogin(ctx, p)

	case control.MethodCancelLogin:
		d.mu.Lock()
		if l := d.login; l != nil {
			l.cancel()
			d.login = nil
		}
		d.mu.Unlock()
		d.notify()
		return struct{}{}, nil

	case control.MethodLogout:
		d.stopPass()
		defer d.passMu.Unlock()
		if _, err := signOut(ctx, d.paths); err != nil {
			return nil, err
		}
		d.updateCfg(func(c *config.Config) { c.Server, c.DeviceID, c.DeviceName, c.Paused = "", "", "", false })
		d.mu.Lock()
		d.setEngine(nil)
		d.activity = nil
		d.mu.Unlock()
		d.log.Info("signed out")
		d.notify()
		return struct{}{}, nil

	case control.MethodAddPair:
		p, err := decode[control.AddPairParams](params)
		if err != nil {
			return nil, err
		}
		d.passMu.Lock() // a pass reloads the config; don't race its save
		pair, err := addPair(d.paths, p.Local, p.Remote)
		d.passMu.Unlock()
		if err != nil {
			return nil, err
		}
		d.log.Info("folder pair added", "local", pair.Local, "remote", pair.Remote)
		d.trigger()
		return toControlPair(pair), nil

	case control.MethodAddDefaults:
		d.passMu.Lock()
		added, skipped, err := addDefaults(d.paths)
		d.passMu.Unlock()
		if err != nil {
			return nil, err
		}
		out := control.AddDefaultsResult{Added: []control.Pair{}, Skipped: skipped}
		for _, p := range added {
			out.Added = append(out.Added, toControlPair(p))
		}
		d.trigger()
		return out, nil

	case control.MethodRemovePair:
		p, err := decode[control.PairParams](params)
		if err != nil {
			return nil, err
		}
		d.stopPass()
		pair, err := removePair(ctx, d.paths, d.db, p.ID)
		if err == nil {
			if cfg, err := config.Load(d.paths); err == nil {
				d.updateCfg(func(c *config.Config) { c.Pairs = cfg.Pairs })
			}
		}
		d.passMu.Unlock()
		if err != nil {
			return nil, err
		}
		d.log.Info("folder pair removed", "local", pair.Local, "remote", pair.Remote)
		d.trigger()
		return toControlPair(pair), nil

	case control.MethodAllowDeletes:
		p, err := decode[control.PairParams](params)
		if err != nil {
			return nil, err
		}
		pair, err := allowDeletes(ctx, d.paths, d.db, p.ID)
		if err != nil {
			return nil, err
		}
		d.trigger()
		return toControlPair(pair), nil

	case control.MethodRemoteFolders:
		d.mu.Lock()
		signedIn := d.eng != nil
		d.mu.Unlock()
		if !signedIn {
			return nil, errNotSignedIn
		}
		return remoteFolders(ctx, d.db)

	case control.MethodVaultBackups:
		return toControlFiles(vaultStore(d.paths))

	case control.MethodVaultBackup:
		eng := d.engine()
		if eng == nil {
			return nil, errNotSignedIn
		}
		f, err := d.backupNow(ctx, eng.API)
		if err != nil {
			return nil, err
		}
		return control.VaultFile(f), nil

	case control.MethodVaultRestore:
		p, err := decode[control.VaultRestoreParams](params)
		if err != nil {
			return nil, err
		}
		eng := d.engine()
		if eng == nil {
			return nil, errNotSignedIn
		}
		d.vaultMu.Lock()
		defer d.vaultMu.Unlock()
		res, err := restoreVault(ctx, eng.API, p)
		if err == nil {
			d.log.Info("password vault restored from a backup", "file", p.Backup, "items", res.Items, "problems", len(res.Problems))
		}
		return res, err
	}
	return nil, &control.Error{Code: control.CodeBadRequest, Message: "unknown method " + method}
}

// engine returns the signed-in account's engine, or nil.
func (d *daemon) engine() *syncengine.Engine {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.eng
}

// syncNow asks for a pass; with wait, it returns that pass's results.
func (d *daemon) syncNow(ctx context.Context, wait bool) (control.SyncResult, error) {
	d.mu.Lock()
	if d.eng == nil {
		d.mu.Unlock()
		return control.SyncResult{}, errNotSignedIn
	}
	if d.cfg.Paused {
		d.mu.Unlock()
		return control.SyncResult{}, errPaused
	}
	var ch chan passOutcome
	if wait {
		ch = make(chan passOutcome, 1)
		d.waiting = append(d.waiting, ch)
	}
	d.mu.Unlock()
	d.trigger()
	if !wait {
		return control.SyncResult{}, nil
	}
	select {
	case <-ctx.Done():
		return control.SyncResult{}, ctx.Err()
	case out := <-ch:
		return out.res, out.err
	}
}

// startLogin starts a browser sign-in and returns the approval page's
// address once it is ready. The outcome shows in the status.
func (d *daemon) startLogin(ctx context.Context, p control.LoginParams) (control.LoginResult, error) {
	server, err := config.ParseServer(p.Server)
	if err != nil {
		return control.LoginResult{}, err
	}
	name := strings.TrimSpace(p.DeviceName)
	if name == "" {
		name = d.host
	}
	lctx, cancel := context.WithCancel(d.ctx)
	run := &loginRun{server: server, cancel: cancel}
	d.mu.Lock()
	if d.eng != nil {
		d.mu.Unlock()
		cancel()
		return control.LoginResult{}, errAlreadySignedIn
	}
	if d.login != nil {
		d.login.cancel()
	}
	d.login = run
	d.mu.Unlock()

	urls := make(chan string, 1)
	failed := make(chan error, 1)
	go func() {
		err := d.runLogin(lctx, run, name, urls)
		if err != nil {
			failed <- err
		}
	}()
	select {
	case u := <-urls:
		return control.LoginResult{URL: u}, nil
	case err := <-failed:
		return control.LoginResult{}, err
	case <-ctx.Done():
		return control.LoginResult{}, ctx.Err()
	}
}

func (d *daemon) runLogin(ctx context.Context, run *loginRun, name string, urls chan<- string) error {
	defer run.cancel()
	store := secrets.Open(d.paths, run.server)
	c := api.New(run.server, store, "kumokeep-sync/"+version)
	dev, err := login.Login(ctx, c, login.Request{
		DeviceName: name,
		Open: func(u string) {
			d.mu.Lock()
			run.url = u
			d.mu.Unlock()
			d.notify()
			urls <- u
		},
		DoneTitle:  "KumoKeep",
		DoneText:   i18n.T("login_page_done"),
		DeniedText: i18n.T("login_page_denied"),
	})

	d.mu.Lock()
	current := d.login == run
	if err != nil {
		if current {
			if ctx.Err() != nil && d.ctx.Err() == nil {
				err = errLoginCancelled
			}
			run.url, run.err = "", toControl(err)
		}
		d.mu.Unlock()
		d.notify()
		return err
	}
	if !current { // cancelled just as it finished
		d.mu.Unlock()
		return errLoginCancelled
	}
	d.mu.Unlock()

	d.stopPass()
	defer d.passMu.Unlock()
	if err := signedIn(d.paths, run.server, dev.ID, dev.Name); err != nil {
		return d.loginFailed(run, err)
	}
	d.updateCfg(func(c *config.Config) { c.Server, c.DeviceID, c.DeviceName = run.server, dev.ID, dev.Name })
	d.mu.Lock()
	d.activity = nil
	d.mu.Unlock()
	if err := d.startEngine(d.ctx); err != nil {
		return d.loginFailed(run, err)
	}
	d.mu.Lock()
	if d.login == run {
		d.login = nil
	}
	d.mu.Unlock()
	d.log.Info("signed in", "server", run.server, "device", dev.Name)
	d.notify()
	d.trigger()
	return nil
}

func (d *daemon) loginFailed(run *loginRun, err error) error {
	d.mu.Lock()
	run.url, run.err = "", toControl(err)
	d.mu.Unlock()
	d.notify()
	return err
}

// eventLoop follows the server's change stream while signed in and wakes
// the loop on each change, reconnecting with backoff.
func (d *daemon) eventLoop(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		d.mu.Lock()
		eng, changed := d.eng, d.engChanged
		d.mu.Unlock()
		if eng == nil {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			continue
		}
		ectx, cancel := context.WithCancel(ctx)
		go func() {
			select {
			case <-changed:
				cancel()
			case <-ectx.Done():
			}
		}()
		start := time.Now()
		err := eng.API.Events(ectx, func(int64) { d.trigger() })
		stopped := ectx.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return
		}
		if stopped { // signed in or out meanwhile
			backoff = time.Second
			continue
		}
		if errors.Is(err, api.ErrSignedOut) {
			d.trigger() // the next pass notices and stops syncing
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			continue
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		d.log.Debug("event stream ended; reconnecting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-changed:
			continue
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 2*time.Minute)
		d.trigger() // catch anything missed while disconnected
	}
}

// rewatch adds an inotify watch on every folder of every pair, and on the
// config folder. Adding is idempotent; removed folders drop their watch.
func (d *daemon) rewatch() {
	if d.watcher == nil {
		return
	}
	add := func(p string) bool {
		err := d.watcher.Add(p)
		if errors.Is(err, syscall.ENOSPC) {
			if !d.noWatch {
				d.log.Warn("out of inotify watches; checking for changes every minute instead. Raise fs.inotify.max_user_watches to fix this")
			}
			d.noWatch = true
			return false
		}
		return true
	}
	add(d.paths.Config)
	d.mu.Lock()
	pairs := d.cfg.Pairs
	d.mu.Unlock()
	for _, p := range pairs {
		filepath.WalkDir(p.Local, func(path string, e fs.DirEntry, err error) error {
			if err != nil || !e.IsDir() {
				return nil
			}
			if path != p.Local && (e.Name() == ".git" || strings.HasPrefix(e.Name(), ".Trash")) {
				return filepath.SkipDir
			}
			if !add(path) {
				return filepath.SkipAll
			}
			return nil
		})
	}
}

// watchLoop turns bursts of file events into one wake-up.
func (d *daemon) watchLoop(ctx context.Context) {
	var timer *time.Timer
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-d.watcher.Events:
			if !ok {
				return
			}
			name := filepath.Base(ev.Name)
			if strings.HasPrefix(name, ignore.TempPrefix) || strings.HasPrefix(name, ".config.json.tmp") {
				continue // our own downloads in progress and config writes
			}
			if filepath.Dir(ev.Name) == d.paths.Config && name != "config.json" {
				continue // credentials file, editor swap files
			}
			if timer == nil {
				timer = time.AfterFunc(debounce, d.trigger)
			} else {
				timer.Reset(debounce)
			}
		case err, ok := <-d.watcher.Errors:
			if !ok {
				return
			}
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				d.trigger() // events were dropped: rescan
			} else {
				d.log.Debug("watcher error", "err", err)
			}
		}
	}
}
