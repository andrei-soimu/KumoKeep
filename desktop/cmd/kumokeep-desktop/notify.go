package main

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
)

// notify shows a desktop notification for problems that need the user:
// new conflicts, deletions held by the guard, and being signed out by the
// server. Nothing is shown for the first status after connecting, which
// only reflects what was already there.
func (a *App) notify(old, cur State) {
	if a.notes == nil {
		return
	}
	for _, n := range notices(old, cur) {
		a.notes.SendNotification(notifications.NotificationOptions{ID: "kumokeep-" + n.id, Title: n.title, Body: n.body})
	}
}

type notice struct{ id, title, body string }

// notices lists what changed between two states that the user should hear
// about.
func notices(old, cur State) []notice {
	if old.Status == nil || cur.Status == nil {
		return nil
	}
	var out []notice
	o, c := old.Status, cur.Status
	if c.State == control.StateSignedOut && c.Error != nil && (o.State != control.StateSignedOut || o.Error == nil) {
		out = append(out, notice{"signed-out", i18n.T("notify_signed_out_title"), i18n.T("notify_signed_out_body")})
	}
	before := map[string]control.Pair{}
	for _, p := range o.Pairs {
		before[p.ID] = p
	}
	for _, p := range c.Pairs {
		b, known := before[p.ID]
		if !known {
			continue // just added
		}
		if held := p.HeldLocal + p.HeldRemote; held > 0 && b.HeldLocal+b.HeldRemote == 0 {
			out = append(out, notice{"held-" + p.ID, i18n.T("notify_held_title"),
				i18n.T("notify_held_body", map[string]any{"Folder": tildify(p.Local), "Count": held})})
		}
		if len(p.Conflicts) > len(b.Conflicts) {
			seen := map[string]bool{}
			for _, x := range b.Conflicts {
				seen[x] = true
			}
			var fresh []string
			for _, x := range p.Conflicts {
				if !seen[x] {
					fresh = append(fresh, x)
				}
			}
			body := i18n.T("notify_conflicts_body", map[string]any{"Count": len(fresh)})
			if len(fresh) == 1 {
				body = i18n.T("notify_conflict_body", map[string]any{"File": filepath.Base(fresh[0])})
			}
			out = append(out, notice{fmt.Sprintf("conflict-%d", time.Now().UnixNano()), i18n.T("notify_conflict_title"), body})
		}
	}
	return out
}
