package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
)

// Daemon connection states.
const (
	DaemonConnecting = "connecting"
	DaemonRunning    = "running"
	DaemonStopped    = "stopped"
)

// Errors of the app itself; the window translates codes like the daemon's.
const (
	codeDaemonStopped  = "daemon_stopped"
	codeServiceMissing = "service_missing"
	codeNotSynced      = "not_synced" // a path outside the synced folders
)

// State is what the window shows; it is sent as the "state" event.
type State struct {
	Daemon string          `json:"daemon"`
	Status *control.Status `json:"status"`
}

// App is the service the window calls (as "main.App.<Method>"), and the
// connection to the daemon.
type App struct {
	paths  config.Paths
	app    *application.App
	window *application.WebviewWindow
	tray   *tray
	notes  *notifications.NotificationService

	connected chan struct{} // closed once the first state is known

	mu     sync.Mutex
	client *control.Client
	state  State
	wakeUp chan struct{} // retry connecting now
}

// ServiceStartup is called by Wails when the app starts.
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	go a.follow(ctx)
	return nil
}

// follow keeps a connection to the daemon, passing its status on to the
// window, the tray and notifications. It retries every 2 seconds while the
// daemon isn't running.
func (a *App) follow(ctx context.Context) {
	a.mu.Lock()
	a.wakeUp = make(chan struct{}, 1)
	a.mu.Unlock()
	var once sync.Once
	for ctx.Err() == nil {
		c, err := control.Dial(ctx, a.paths.SocketFile())
		var events <-chan control.Status
		if err == nil {
			if events, err = c.Subscribe(ctx); err != nil {
				c.Close()
			}
		}
		if err != nil {
			a.setState(State{Daemon: DaemonStopped}, nil)
			once.Do(func() { close(a.connected) })
			select {
			case <-ctx.Done():
				return
			case <-a.wakeUp:
			case <-time.After(2 * time.Second):
			}
			continue
		}
		for st := range events {
			a.setState(State{Daemon: DaemonRunning, Status: &st}, c)
			once.Do(func() { close(a.connected) })
		}
		c.Close()
	}
}

func (a *App) setState(s State, c *control.Client) {
	a.mu.Lock()
	old := a.state
	a.state, a.client = s, c
	a.mu.Unlock()
	a.app.Event.Emit("state", s)
	a.tray.update(s)
	a.notify(old, s)
}

// call sends a request to the daemon.
func (a *App) call(method string, params, out any) error {
	a.mu.Lock()
	c := a.client
	a.mu.Unlock()
	if c == nil {
		return &control.Error{Code: codeDaemonStopped}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := c.Call(ctx, method, params, out)
	if errors.Is(err, control.ErrClosed) {
		return &control.Error{Code: codeDaemonStopped}
	}
	return err
}

// State returns the current state; the window then follows "state" events.
func (a *App) State() State {
	select {
	case <-a.connected:
	case <-time.After(3 * time.Second):
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Daemon == "" {
		return State{Daemon: DaemonConnecting}
	}
	return a.state
}

// Info is what the window needs once.
type Info struct {
	Language string `json:"language"`
	Hostname string `json:"hostname"`
	Home     string `json:"home"`
	Version  string `json:"version"`
}

func (a *App) Info() Info {
	host, _ := os.Hostname()
	home, _ := os.UserHomeDir()
	return Info{Language: i18n.FromEnv(), Hostname: host, Home: home, Version: version}
}

func (a *App) SyncNow() error { return a.call(control.MethodSync, control.SyncParams{}, nil) }
func (a *App) Pause() error   { return a.call(control.MethodPause, nil, nil) }
func (a *App) Resume() error  { return a.call(control.MethodResume, nil, nil) }

// Login starts a sign-in and opens the approval page in the browser.
func (a *App) Login(server, deviceName string) (string, error) {
	var res control.LoginResult
	if err := a.call(control.MethodLogin, control.LoginParams{Server: server, DeviceName: deviceName}, &res); err != nil {
		return "", err
	}
	a.OpenURL(res.URL)
	return res.URL, nil
}

func (a *App) CancelLogin() error { return a.call(control.MethodCancelLogin, nil, nil) }
func (a *App) Logout() error      { return a.call(control.MethodLogout, nil, nil) }

func (a *App) AddPair(local, remote string) (control.Pair, error) {
	var p control.Pair
	err := a.call(control.MethodAddPair, control.AddPairParams{Local: local, Remote: remote}, &p)
	return p, err
}

func (a *App) AddDefaults() (control.AddDefaultsResult, error) {
	var res control.AddDefaultsResult
	err := a.call(control.MethodAddDefaults, nil, &res)
	return res, err
}

func (a *App) RemovePair(id string) error {
	return a.call(control.MethodRemovePair, control.PairParams{ID: id}, nil)
}

func (a *App) AllowDeletes(id string) error {
	return a.call(control.MethodAllowDeletes, control.PairParams{ID: id}, nil)
}

func (a *App) RemoteFolders() ([]string, error) {
	var out []string
	err := a.call(control.MethodRemoteFolders, nil, &out)
	return out, err
}

// ChooseFolder asks for a local folder; "" if cancelled.
func (a *App) ChooseFolder() (string, error) {
	home, _ := os.UserHomeDir()
	p, err := a.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle(i18n.T("app_choose_folder")).
		SetDirectory(home).
		AttachToWindow(a.window).
		PromptForSingleSelection()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "cancel") {
		return "", nil
	}
	return p, err
}

// synced reports whether p is in a synced folder: the window only opens
// those.
func (a *App) synced(p string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state.Status == nil || !filepath.IsAbs(p) {
		return false
	}
	p = filepath.Clean(p)
	for _, pair := range a.state.Status.Pairs {
		if p == pair.Local || strings.HasPrefix(p, pair.Local+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// Open opens a synced file or folder with its default app.
func (a *App) Open(p string) error {
	if !a.synced(p) {
		return &control.Error{Code: codeNotSynced}
	}
	return a.app.Browser.OpenFile(p)
}

// ShowInFolder opens the file manager with p selected.
func (a *App) ShowInFolder(p string) error {
	if !a.synced(p) {
		return &control.Error{Code: codeNotSynced}
	}
	if bus, err := dbus.SessionBus(); err == nil {
		u := (&url.URL{Scheme: "file", Path: p}).String()
		call := bus.Object("org.freedesktop.FileManager1", "/org/freedesktop/FileManager1").
			Call("org.freedesktop.FileManager1.ShowItems", 0, []string{u}, "")
		if call.Err == nil {
			return nil
		}
	}
	return a.app.Browser.OpenFile(filepath.Dir(p))
}

// OpenURL opens a web page in the browser.
func (a *App) OpenURL(u string) error {
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return &control.Error{Code: control.CodeBadRequest}
	}
	return a.app.Browser.OpenURL(u)
}

// OpenWeb opens the server's web app.
func (a *App) OpenWeb() error {
	a.mu.Lock()
	st := a.state.Status
	a.mu.Unlock()
	if st == nil || st.Server == "" {
		return &control.Error{Code: control.CodeNotSignedIn}
	}
	return a.OpenURL(st.Server + "/")
}

// StartService enables and starts the sync daemon's systemd user service.
func (a *App) StartService() error {
	out, err := exec.Command("systemctl", "--user", "enable", "--now", "kumokeep-sync.service").CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "not found") || strings.Contains(msg, "does not exist") {
			return &control.Error{Code: codeServiceMissing, Message: msg}
		}
		return &control.Error{Code: control.CodeInternal, Message: fmt.Sprintf("%v: %s", err, msg)}
	}
	a.mu.Lock()
	if a.wakeUp != nil {
		select {
		case a.wakeUp <- struct{}{}:
		default:
		}
	}
	a.mu.Unlock()
	return nil
}

// autostartOptions start the app in the tray at login.
var autostartOptions = application.AutostartOptions{Identifier: "kumokeep-desktop", Arguments: []string{"--hidden"}}

func (a *App) Autostart() (bool, error) { return a.app.Autostart.IsEnabled() }

func (a *App) SetAutostart(on bool) error {
	if on {
		return a.app.Autostart.EnableWithOptions(autostartOptions)
	}
	return a.app.Autostart.Disable()
}

// ShowWindow brings the window to the front.
func (a *App) ShowWindow() {
	a.window.Show()
	a.window.UnMinimise()
	a.window.Focus()
}
