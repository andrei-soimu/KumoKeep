package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/syncengine"
)

// Folder pair changes, shared by the daemon (over the control socket) and
// the CLI (when no daemon runs). Each reads the config file afresh, changes
// it and saves it.

func addPair(paths config.Paths, local, remote string) (config.Pair, error) {
	cfg, err := config.Load(paths)
	if err != nil {
		return config.Pair{}, err
	}
	p, err := cfg.NewPair(local, remote)
	if err != nil {
		return config.Pair{}, err
	}
	cfg.Pairs = append(cfg.Pairs, p)
	return p, cfg.Save(paths)
}

// addDefaults sets up the suggested pairs: files, notes and photos.
func addDefaults(paths config.Paths) (added []config.Pair, skipped []control.Skipped, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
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
	cfg, err := config.Load(paths)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range defaults {
		if err := os.MkdirAll(d.local, 0o755); err != nil {
			return nil, nil, err
		}
		p, err := cfg.NewPair(d.local, d.remote)
		if err != nil {
			skipped = append(skipped, control.Skipped{Local: d.local, Error: toControl(err)})
			continue
		}
		cfg.Pairs = append(cfg.Pairs, p)
		added = append(added, p)
	}
	return added, skipped, cfg.Save(paths)
}

// removePair stops syncing a pair; the files stay on both sides. No pass
// may run meanwhile.
func removePair(ctx context.Context, paths config.Paths, db *state.DB, idOrLocal string) (config.Pair, error) {
	cfg, err := config.Load(paths)
	if err != nil {
		return config.Pair{}, err
	}
	p, err := cfg.Pair(idOrLocal)
	if err != nil {
		return config.Pair{}, err
	}
	var kept []config.Pair
	for _, q := range cfg.Pairs {
		if q.ID != p.ID {
			kept = append(kept, q)
		}
	}
	cfg.Pairs = kept
	if err := cfg.Save(paths); err != nil {
		return config.Pair{}, err
	}
	return p, db.ForgetPair(ctx, p.ID)
}

func allowDeletes(ctx context.Context, paths config.Paths, db *state.DB, idOrLocal string) (config.Pair, error) {
	cfg, err := config.Load(paths)
	if err != nil {
		return config.Pair{}, err
	}
	p, err := cfg.Pair(idOrLocal)
	if err != nil {
		return config.Pair{}, err
	}
	return p, db.AllowDeletes(ctx, p.ID)
}

// signOut revokes this device on the server (if it can be reached) and
// forgets the sign-in; synced files stay. The caller holds the token lock,
// or is the daemon.
func signOut(ctx context.Context, paths config.Paths) (server string, err error) {
	cfg, err := config.Load(paths)
	if err != nil {
		return "", err
	}
	if cfg.Server == "" {
		return "", errNotSignedIn
	}
	store := secrets.Open(paths, cfg.Server)
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	api.New(cfg.Server, store, "kumokeep-sync/"+version).RevokeSelf(rctx) // offline or already revoked: forget it anyway
	cancel()
	if err := store.Delete(); err != nil {
		return "", err
	}
	server = cfg.Server
	cfg.Server, cfg.DeviceID, cfg.DeviceName = "", "", ""
	cfg.Paused = false // a new sign-in starts syncing
	return server, cfg.Save(paths)
}

// signedIn stores a new sign-in, dropping the tokens of a previous server.
func signedIn(paths config.Paths, server, deviceID, deviceName string) error {
	cfg, err := config.Load(paths)
	if err != nil {
		return err
	}
	if cfg.Server != "" && cfg.Server != server {
		secrets.Open(paths, cfg.Server).Delete()
	}
	cfg.Server, cfg.DeviceID, cfg.DeviceName = server, deviceID, deviceName
	return cfg.Save(paths)
}

func setPaused(paths config.Paths, paused bool) (*config.Config, error) {
	cfg, err := config.Load(paths)
	if err != nil {
		return nil, err
	}
	cfg.Paused = paused
	return cfg, cfg.Save(paths)
}

func toControlPair(p config.Pair) control.Pair {
	return control.Pair{ID: p.ID, Local: p.Local, Remote: p.Remote, Conflicts: []string{}}
}

// pairStatuses reads each pair's status and conflicts from the state DB.
func pairStatuses(ctx context.Context, db *state.DB, cfg *config.Config) ([]control.Pair, error) {
	out := []control.Pair{}
	for _, p := range cfg.Pairs {
		cp := toControlPair(p)
		st, err := db.Status(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		cp.LastSync, cp.HeldLocal, cp.HeldRemote = st.LastSyncAt, st.HeldLocal, st.HeldRemote
		cp.Error = pairError(st.Error)
		conflicts, err := db.Conflicts(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range conflicts {
			cp.Conflicts = append(cp.Conflicts, filepath.Join(p.Local, c.ConflictPath))
		}
		out = append(out, cp)
	}
	return out, nil
}

func toControlResults(cfg *config.Config, results map[string]*syncengine.PairResult) control.SyncResult {
	var out control.SyncResult
	for _, p := range cfg.Pairs {
		r := results[p.ID]
		if r == nil {
			continue
		}
		out.Pairs = append(out.Pairs, control.PairResult{
			ID: p.ID, Uploaded: r.Uploaded, Downloaded: r.Downloaded, Moved: r.Moved, Conflicts: r.Conflicts,
			DeletedLocal: r.DeletedLocal, DeletedRemote: r.DeletedRemote, Held: r.Held,
			Errors: r.Errors, Warnings: r.Warnings,
		})
	}
	return out
}

// remoteFolders lists the server folders known from the last pass, for
// choosing a pair's server folder.
func remoteFolders(ctx context.Context, db *state.DB) ([]string, error) {
	nodes, err := db.RemoteNodes(ctx)
	if err != nil {
		return nil, err
	}
	paths := map[string]string{} // id → path; "" is the root
	var resolve func(id string, depth int) (string, bool)
	resolve = func(id string, depth int) (string, bool) {
		if p, ok := paths[id]; ok {
			return p, true
		}
		n, ok := nodes[id]
		if !ok || depth > 64 {
			return "", false
		}
		if n.ParentID == "" {
			paths[id] = ""
			return "", true
		}
		parent, ok := resolve(n.ParentID, depth+1)
		if !ok {
			return "", false
		}
		paths[id] = parent + "/" + n.Name
		return paths[id], true
	}
	out := []string{"/"}
	for id, n := range nodes {
		if !n.IsDir() || n.ParentID == "" {
			continue
		}
		if p, ok := resolve(id, 0); ok && strings.Count(p, "/") <= 3 {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	if len(out) > 1000 {
		out = out[:1000]
	}
	return out, nil
}
