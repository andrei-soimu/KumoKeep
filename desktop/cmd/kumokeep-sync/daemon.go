package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/ignore"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

const (
	// rescanEvery catches anything inotify missed (events can be dropped).
	rescanEvery = 15 * time.Minute
	// rescanNoWatch is used when inotify watches ran out.
	rescanNoWatch = time.Minute
	// debounce groups a burst of local changes into one pass.
	debounce = 2 * time.Second
)

// cmdRun is the daemon: it syncs at start, on local changes (inotify), on
// server changes (event stream), every 15 minutes, and again shortly after a
// pass that left something busy.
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
	eng, db, err := e.engine(ctx, log)
	if err != nil {
		return err
	}
	defer db.Close()
	log.Info("kumokeep-sync started", "version", version, "server", e.cfg.Server, "pairs", len(e.cfg.Pairs))

	d := &daemon{env: e, eng: eng, log: log, wake: make(chan struct{}, 1)}
	if d.watcher, err = fsnotify.NewWatcher(); err != nil {
		log.Warn("file watching unavailable; checking every minute instead", "err", err)
	} else {
		defer d.watcher.Close()
		go d.watchLoop(ctx)
	}
	go d.eventLoop(ctx)
	return d.loop(ctx)
}

type daemon struct {
	env     *env
	eng     *syncengine.Engine
	log     *slog.Logger
	watcher *fsnotify.Watcher
	wake    chan struct{}
	// noWatch: inotify watches ran out, so rescan more often.
	noWatch bool
}

func (d *daemon) trigger() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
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

		again, err := d.pass(ctx)
		if errors.Is(err, api.ErrSignedOut) {
			d.log.Error("this device was signed out (revoked on the Devices page, or unused for 30 days); run kumokeep-sync login")
			return err
		}
		if err != nil {
			again = true
		}
		if again {
			retry.Reset(syncengine.DefaultSettle + time.Second)
			if err != nil {
				retry.Reset(30 * time.Second) // server unreachable: back off
			}
		}
	}
}

// pass reloads the config (pairs may have been added), syncs and re-arms
// the watches. It reports whether to pass again soon.
func (d *daemon) pass(ctx context.Context) (bool, error) {
	if cfg, err := config.Load(d.env.paths); err == nil {
		if cfg.Server != d.env.cfg.Server || cfg.DeviceID != d.env.cfg.DeviceID {
			return false, api.ErrSignedOut // signed out or into another account meanwhile
		}
		d.env.cfg, d.eng.Config = cfg, cfg
	}
	start := time.Now()
	results, err := d.eng.Pass(ctx)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, api.ErrSignedOut) {
			d.log.Warn("sync pass failed", "err", err)
		}
		return false, err
	}
	again := false
	for id, r := range results {
		if r.Changed() || len(r.Errors) > 0 || r.Held {
			d.log.Info("pass", "pair", id, "up", r.Uploaded, "down", r.Downloaded, "moved", r.Moved,
				"deleted_local", r.DeletedLocal, "deleted_remote", r.DeletedRemote, "conflicts", r.Conflicts,
				"errors", len(r.Errors), "held", r.Held, "took", time.Since(start).Round(time.Millisecond).String())
		}
		again = again || r.Retry
	}
	d.rewatch()
	return again, nil
}

// eventLoop follows the server's change stream and wakes the loop on each
// change, reconnecting with backoff.
func (d *daemon) eventLoop(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := d.eng.API.Events(ctx, func(int64) { d.trigger() })
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, api.ErrSignedOut) {
			d.trigger() // the main loop notices and stops
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		d.log.Debug("event stream ended; reconnecting", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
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
	add(d.env.paths.Config)
	for _, p := range d.env.cfg.Pairs {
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
