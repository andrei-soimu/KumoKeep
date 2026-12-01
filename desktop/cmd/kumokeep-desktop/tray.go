package main

import (
	_ "embed"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
)

// Icons, drawn in icons/*.svg and packaging/io.kumokeep.Desktop.svg
// ("make desktop-icons" renders them).
var (
	//go:embed icons/app.png
	iconApp []byte
	//go:embed icons/idle.png
	iconIdle []byte
	//go:embed icons/syncing.png
	iconSyncing []byte
	//go:embed icons/paused.png
	iconPaused []byte
	//go:embed icons/alert.png
	iconAlert []byte
	//go:embed icons/off.png
	iconOff []byte
)

// tray is the status icon (StatusNotifierItem) and its menu.
type tray struct {
	a  *App
	st *application.SystemTray

	mu   sync.Mutex
	last string // what the menu shows, to rebuild it only on change
}

func newTray(a *App) *tray {
	t := &tray{a: a, st: a.app.SystemTray.New()}
	t.st.SetLabel("KumoKeep") // the item's title for the desktop (defaults to "Wails")
	t.st.SetIcon(iconOff)
	t.st.SetTooltip("KumoKeep")
	t.st.OnClick(a.ShowWindow)
	t.update(State{Daemon: DaemonConnecting})
	return t
}

// summary is the tray's view of a state: an icon and one line.
func summary(s State) (icon []byte, line string, attention bool) {
	st := s.Status
	switch {
	case s.Daemon == DaemonConnecting:
		return iconOff, i18n.T("tray_connecting"), false
	case s.Daemon != DaemonRunning || st == nil:
		return iconOff, i18n.T("tray_service_stopped"), true
	case st.State == control.StateSignedOut:
		return iconAlert, i18n.T("tray_signed_out"), true
	}
	held, conflicts, broken := 0, 0, 0
	for _, p := range st.Pairs {
		held += p.HeldLocal + p.HeldRemote
		conflicts += len(p.Conflicts)
		if p.Error != nil {
			broken++
		}
	}
	switch {
	case st.State == control.StatePaused:
		return iconPaused, i18n.T("tray_paused"), false
	case held > 0:
		return iconAlert, i18n.T("tray_held"), true
	case st.State == control.StateOffline:
		return iconAlert, i18n.T("tray_offline"), true
	case broken > 0:
		return iconAlert, i18n.T("tray_problems"), true
	case conflicts > 0:
		return iconAlert, i18n.T("tray_conflicts", map[string]any{"Count": conflicts}), true
	case st.State == control.StateSyncing:
		return iconSyncing, i18n.T("tray_syncing"), false
	case len(st.Pairs) == 0:
		return iconAlert, i18n.T("tray_no_pairs"), true
	}
	return iconIdle, i18n.T("tray_up_to_date"), false
}

func (t *tray) update(s State) {
	icon, line, _ := summary(s)
	running := s.Daemon == DaemonRunning && s.Status != nil
	signedIn := running && s.Status.State != control.StateSignedOut
	paused := running && s.Status.State == control.StatePaused
	var pairs []control.Pair
	if running {
		pairs = s.Status.Pairs
	}

	key := fmt.Sprint(line, running, signedIn, paused)
	for _, p := range pairs {
		key += "|" + p.Local
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.st.SetIcon(icon)
	t.st.SetTooltip("KumoKeep · " + line)
	if key == t.last {
		return
	}
	t.last = key

	a := t.a
	m := a.app.NewMenu()
	m.Add(line).SetEnabled(false)
	m.AddSeparator()
	m.Add(i18n.T("tray_open")).OnClick(func(*application.Context) { a.ShowWindow() })
	switch len(pairs) {
	case 0:
	case 1:
		p := pairs[0]
		m.Add(i18n.T("tray_open_folder")).OnClick(func(*application.Context) { a.Open(p.Local) })
	default:
		sub := m.AddSubmenu(i18n.T("tray_open_folder"))
		for _, p := range pairs {
			sub.Add(tildify(p.Local)).OnClick(func(*application.Context) { a.Open(p.Local) })
		}
	}
	if signedIn {
		m.Add(i18n.T("tray_open_web")).OnClick(func(*application.Context) { a.OpenWeb() })
		m.AddSeparator()
		m.Add(i18n.T("tray_sync_now")).SetEnabled(!paused).OnClick(func(*application.Context) { a.SyncNow() })
		if paused {
			m.Add(i18n.T("tray_resume")).OnClick(func(*application.Context) { a.Resume() })
		} else {
			m.Add(i18n.T("tray_pause")).OnClick(func(*application.Context) { a.Pause() })
		}
	}
	m.AddSeparator()
	m.Add(i18n.T("tray_quit")).OnClick(func(*application.Context) { a.app.Quit() })
	t.st.SetMenu(m)
}

func tildify(p string) string {
	if home, err := os.UserHomeDir(); err == nil && (p == home || strings.HasPrefix(p, home+"/")) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
