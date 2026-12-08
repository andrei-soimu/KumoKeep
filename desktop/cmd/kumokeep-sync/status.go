package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
)

func cmdStatus(ctx context.Context, w io.Writer) error {
	e, err := load()
	if err != nil {
		return err
	}
	var st control.Status
	running := false
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		running = true
		err = c.Call(ctx, control.MethodStatus, nil, &st)
	} else {
		st, err = localStatus(ctx, e)
	}
	if err != nil {
		return err
	}

	if st.Server == "" {
		fmt.Fprintln(w, i18n.T("status_signed_out"))
	} else {
		fmt.Fprintln(w, i18n.T("status_server", map[string]any{"Server": st.Server, "Device": st.DeviceName}))
		if st.TokensInFile {
			fmt.Fprintln(w, i18n.T("warn_no_keyring", map[string]any{"Path": filepath.Join(e.paths.Config, "credentials")}))
		}
	}
	if st.Error != nil {
		fmt.Fprintln(w, "! "+describe(st.Error))
	}
	if st.Login != nil && st.Login.URL != "" {
		fmt.Fprintln(w, i18n.T("status_login_pending", map[string]any{"URL": st.Login.URL}))
	}
	switch {
	case !running:
		fmt.Fprintln(w, i18n.T("status_daemon_stopped"))
	case st.State == control.StatePaused:
		fmt.Fprintln(w, i18n.T("status_daemon_paused"))
	case st.State == control.StateSyncing:
		fmt.Fprintln(w, i18n.T("status_daemon_syncing"))
	default:
		fmt.Fprintln(w, i18n.T("status_daemon_running"))
	}
	if line := lastBackupLine(st.Vault); line != "" {
		fmt.Fprintln(w, line)
	}
	if len(st.Pairs) == 0 {
		fmt.Fprintln(w, "\n"+i18n.T("no_pairs"))
		return nil
	}
	fmt.Fprintln(w)
	for _, p := range st.Pairs {
		fmt.Fprintf(w, "[%s] %s ↔ %s\n", p.ID, tildify(p.Local), p.Remote)
		switch {
		case p.HeldLocal > 0 && p.HeldRemote > 0:
			fmt.Fprintln(w, "  ! "+i18n.T("status_held", map[string]any{"Local": p.HeldLocal, "Remote": p.HeldRemote, "ID": p.ID}))
		case p.HeldLocal > 0:
			fmt.Fprintln(w, "  ! "+i18n.T("status_held_local", map[string]any{"Count": p.HeldLocal, "ID": p.ID}))
		case p.HeldRemote > 0:
			fmt.Fprintln(w, "  ! "+i18n.T("status_held_remote", map[string]any{"Count": p.HeldRemote, "ID": p.ID}))
		case p.Error != nil:
			fmt.Fprintln(w, "  ! "+describeStatus(p.Error))
		case p.LastSync.IsZero():
			fmt.Fprintln(w, "  "+i18n.T("status_never"))
		default:
			fmt.Fprintln(w, "  "+i18n.T("status_synced", map[string]any{"When": ago(time.Since(p.LastSync))}))
		}
		if len(p.Conflicts) > 0 {
			fmt.Fprintln(w, "  "+i18n.T("status_conflicts", map[string]any{"Count": len(p.Conflicts)}))
			for _, c := range p.Conflicts {
				fmt.Fprintln(w, "    "+tildify(c))
			}
		}
	}
	return nil
}

// localStatus builds the status from the files when no daemon runs.
func localStatus(ctx context.Context, e *env) (control.Status, error) {
	st := control.Status{Version: version, Server: e.cfg.Server, DeviceName: e.cfg.DeviceName, State: control.StateIdle}
	switch {
	case e.cfg.Server == "":
		st.State = control.StateSignedOut
	case e.cfg.Paused:
		st.State = control.StatePaused
	}
	if e.cfg.Server != "" {
		st.TokensInFile = secrets.Open(e.paths, e.cfg.Server).UsingFile()
	}
	if len(e.cfg.Pairs) == 0 {
		return st, nil
	}
	db, err := e.openDB(ctx)
	if err != nil {
		return st, err
	}
	defer db.Close()
	st.Pairs, err = pairStatuses(ctx, db, e.cfg)
	return st, err
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return i18n.T("ago_now")
	case d < time.Hour:
		return i18n.T("ago_minutes", map[string]any{"Count": int(d.Minutes())})
	case d < 48*time.Hour:
		return i18n.T("ago_hours", map[string]any{"Count": int(d.Hours())})
	}
	return i18n.T("ago_days", map[string]any{"Count": int(d.Hours() / 24)})
}
