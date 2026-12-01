package main

import (
	"bytes"
	"testing"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
)

func running(st control.Status) State { return State{Daemon: DaemonRunning, Status: &st} }

func TestSummary(t *testing.T) {
	i18n.SetLanguage("en")
	pair := control.Pair{ID: "p", Local: "/home/u/KumoKeep", Remote: "/", Conflicts: []string{}}
	for _, c := range []struct {
		name string
		s    State
		icon []byte
		line string
	}{
		{"stopped", State{Daemon: DaemonStopped}, iconOff, "tray_service_stopped"},
		{"signed out", running(control.Status{State: control.StateSignedOut}), iconAlert, "tray_signed_out"},
		{"no pairs", running(control.Status{State: control.StateIdle}), iconAlert, "tray_no_pairs"},
		{"idle", running(control.Status{State: control.StateIdle, Pairs: []control.Pair{pair}}), iconIdle, "tray_up_to_date"},
		{"syncing", running(control.Status{State: control.StateSyncing, Pairs: []control.Pair{pair}}), iconSyncing, "tray_syncing"},
		{"paused wins", running(control.Status{State: control.StatePaused, Pairs: []control.Pair{{HeldLocal: 20}}}), iconPaused, "tray_paused"},
		{"held", running(control.Status{State: control.StateIdle, Pairs: []control.Pair{{HeldRemote: 20}}}), iconAlert, "tray_held"},
		{"offline", running(control.Status{State: control.StateOffline, Pairs: []control.Pair{pair}}), iconAlert, "tray_offline"},
	} {
		icon, line, _ := summary(c.s)
		if !bytes.Equal(icon, c.icon) || line != i18n.T(c.line) {
			t.Errorf("%s: got %q", c.name, line)
		}
	}
	_, line, _ := summary(running(control.Status{State: control.StateIdle, Pairs: []control.Pair{{Conflicts: []string{"a", "b"}}}}))
	if line != "2 conflicts to look at" {
		t.Errorf("conflicts: %q", line)
	}
}

func TestNotices(t *testing.T) {
	i18n.SetLanguage("en")
	base := control.Status{State: control.StateIdle, Pairs: []control.Pair{{ID: "p", Local: "/x/Docs", Conflicts: []string{}}}}
	if n := notices(State{}, running(base)); n != nil {
		t.Fatalf("first status after connecting: %v", n)
	}

	conflict := base
	conflict.Pairs = []control.Pair{{ID: "p", Local: "/x/Docs", Conflicts: []string{"/x/Docs/a (conflict from h).txt"}}}
	n := notices(running(base), running(conflict))
	if len(n) != 1 || n[0].body != "A file was changed here and on the server. Both versions were kept: yours is “a (conflict from h).txt”." {
		t.Fatalf("conflict: %+v", n)
	}
	if n := notices(running(conflict), running(conflict)); n != nil {
		t.Fatalf("same conflict again: %+v", n)
	}

	held := base
	held.Pairs = []control.Pair{{ID: "p", Local: "/x/Docs", HeldRemote: 12, Conflicts: []string{}}}
	if n := notices(running(base), running(held)); len(n) != 1 || n[0].title != "Sync on hold" {
		t.Fatalf("held: %+v", n)
	}
	if n := notices(running(held), running(held)); n != nil {
		t.Fatalf("still held: %+v", n)
	}

	revoked := control.Status{State: control.StateSignedOut, Error: &control.Error{Code: control.CodeSignedOut}}
	if n := notices(running(base), running(revoked)); len(n) != 1 || n[0].id != "signed-out" {
		t.Fatalf("revoked: %+v", n)
	}
	// Signing out on purpose isn't news.
	if n := notices(running(base), running(control.Status{State: control.StateSignedOut})); n != nil {
		t.Fatalf("signed out: %+v", n)
	}
}
