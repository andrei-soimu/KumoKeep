package main

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
)

func cmdStatus(ctx context.Context, w io.Writer) error {
	e, err := load()
	if err != nil {
		return err
	}
	if e.cfg.Server == "" {
		fmt.Fprintln(w, i18n.T("status_signed_out"))
	} else {
		fmt.Fprintln(w, i18n.T("status_server", map[string]any{"Server": e.cfg.Server, "Device": e.cfg.DeviceName}))
		if secrets.Open(e.paths, e.cfg.Server).UsingFile {
			fmt.Fprintln(w, i18n.T("warn_no_keyring", map[string]any{"Path": filepath.Join(e.paths.Config, "credentials")}))
		}
	}
	if e.daemonRunning() {
		fmt.Fprintln(w, i18n.T("status_daemon_running"))
	} else {
		fmt.Fprintln(w, i18n.T("status_daemon_stopped"))
	}
	if len(e.cfg.Pairs) == 0 {
		fmt.Fprintln(w, "\n"+i18n.T("no_pairs"))
		return nil
	}
	db, err := e.openDB(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	fmt.Fprintln(w)
	for _, p := range e.cfg.Pairs {
		st, err := db.Status(ctx, p.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "[%s] %s ↔ %s\n", p.ID, tildify(p.Local), p.Remote)
		switch {
		case st.HeldLocal > 0 || st.HeldRemote > 0:
			fmt.Fprintln(w, "  ! "+i18n.T("status_held", map[string]any{"Local": st.HeldLocal, "Remote": st.HeldRemote, "ID": p.ID}))
		case st.Error != "":
			fmt.Fprintln(w, "  ! "+describeStatus(st.Error))
		case st.LastSyncAt.IsZero():
			fmt.Fprintln(w, "  "+i18n.T("status_never"))
		default:
			fmt.Fprintln(w, "  "+i18n.T("status_synced", map[string]any{"When": ago(time.Since(st.LastSyncAt))}))
		}
		conflicts, err := db.Conflicts(ctx, p.ID)
		if err != nil {
			return err
		}
		if len(conflicts) > 0 {
			fmt.Fprintln(w, "  "+i18n.T("status_conflicts", map[string]any{"Count": len(conflicts)}))
			for _, c := range conflicts {
				fmt.Fprintln(w, "    "+tildify(filepath.Join(p.Local, c.ConflictPath)))
			}
		}
	}
	return nil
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
