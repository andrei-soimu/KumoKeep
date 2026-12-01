// Command kumokeep-desktop is the KumoKeep tray icon and window for Linux.
//
// It shows and changes what the sync daemon (kumokeep-sync run) does, over
// the daemon's control socket (internal/control). It never touches the
// sign-in, the state DB or the synced files itself, so sync keeps going when
// it isn't running. See docs/ARCHITECTURE.md, "Desktop client".
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/ui"
)

var version = "dev"

// appID names the app for the desktop: window grouping, the .desktop file
// and the autostart entry.
const appID = "io.kumokeep.Desktop"

func main() {
	hidden := flag.Bool("hidden", false, "start in the tray, without opening the window")
	showVersion := flag.Bool("version", false, "print the version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	paths, err := config.DefaultPaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	notes := notifications.New()
	a := &App{paths: paths, notes: notes, connected: make(chan struct{})}
	app := application.New(application.Options{
		Name:        "KumoKeep",
		Description: "KumoKeep sync for Linux",
		Icon:        iconApp,
		Services: []application.Service{
			application.NewService(a),
			application.NewService(notes),
		},
		Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(ui.Assets())},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: appID,
			// Starting the app again (from the launcher, say) opens the window.
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { a.ShowWindow() },
		},
		Linux: application.LinuxOptions{
			// Closing the window leaves the tray icon.
			DisableQuitOnLastWindowClosed: true,
			ApplicationID:                 appID,
			ProgramName:                   "kumokeep-desktop",
		},
	})
	a.app = app

	a.window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "KumoKeep",
		Width:            780,
		Height:           660,
		MinWidth:         540,
		MinHeight:        460,
		URL:              "/",
		Hidden:           *hidden,
		BackgroundColour: application.NewRGB(0x0b, 0x0d, 0x10),
	})
	a.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		a.window.Hide()
		e.Cancel()
	})
	a.tray = newTray(a)
	notes.OnNotificationResponse(func(notifications.NotificationResult) { a.ShowWindow() })

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
