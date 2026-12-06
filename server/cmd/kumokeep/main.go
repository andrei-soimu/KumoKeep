// Command kumokeep runs the KumoKeep server and admin tasks.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
	"github.com/andrei-soimu/KumoKeep/server/internal/config"
	"github.com/andrei-soimu/KumoKeep/server/internal/db"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
	"github.com/andrei-soimu/KumoKeep/server/internal/httpserver"
	"github.com/andrei-soimu/KumoKeep/server/internal/jobs"
	"github.com/andrei-soimu/KumoKeep/server/internal/locale"
	"github.com/andrei-soimu/KumoKeep/server/internal/notes"
	"github.com/andrei-soimu/KumoKeep/server/internal/photos"
	"github.com/andrei-soimu/KumoKeep/server/internal/vault"
)

var version = "dev"

const usage = `Usage: kumokeep <command> [flags]

Commands:
  serve                    Run the server (default)
  admin create [flags]     Create a user (prompts for the password)
  admin reset-two-step --username NAME
                           Turn two-step sign-in off for a user who lost
                           every second step and recovery code
  health                   Check that the server on KUMOKEEP_ADDR answers
                           (for container health checks)
  version                  Print the version

Configuration is read from KUMOKEEP_* environment variables; see docs/ARCHITECTURE.md.
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}

	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "admin":
		err = admin(args)
	case "health":
		err = health()
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// health asks the local server for /api/v1/health, for HEALTHCHECK in the
// Docker image (which has no curl).
func health() error {
	addr := os.Getenv("KUMOKEEP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("KUMOKEEP_ADDR: %w", err)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/api/v1/health")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health: %s", resp.Status)
	}
	return nil
}

// setup loads config, builds the logger, opens the database and runs migrations.
type services struct {
	cfg    *config.Config
	log    *slog.Logger
	auth   *auth.Service
	files  *files.Service
	notes  *notes.Service
	jobs   *jobs.Queue
	photos *photos.Service
	vault  *vault.Service
	close  func()
}

func setup(ctx context.Context, newLog func(*config.Config) *slog.Logger) (*services, error) {
	fail := func(err error) (*services, error) { return nil, err }
	cfg, err := config.FromEnv()
	if err != nil {
		return fail(err)
	}
	log := newLog(cfg)
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fail(fmt.Errorf("create data dir: %w", err))
	}
	database, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return fail(err)
	}
	if err := db.Migrate(ctx, database); err != nil {
		database.Close()
		return fail(err)
	}
	filesSvc := files.NewService(database, cfg.DataDir, log)
	filesSvc.MaxUploadBytes = cfg.MaxUploadBytes
	queue := jobs.New(database, log)
	vaultSvc, err := vault.NewService(ctx, database, cfg.BaseURL, cfg.DataDir, log)
	if err != nil {
		database.Close()
		return fail(err)
	}
	return &services{
		cfg: cfg, log: log, auth: auth.NewService(database, log), files: filesSvc,
		notes:  notes.NewService(database, filesSvc, log),
		jobs:   queue,
		photos: photos.NewService(database, filesSvc, queue, photos.FindTools(), cfg.DataDir, log),
		vault:  vaultSvc,
		close:  func() { database.Close() },
	}, nil
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	svc, err := setup(ctx, func(cfg *config.Config) *slog.Logger {
		if cfg.Dev {
			return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
		}
		return slog.New(slog.NewJSONHandler(os.Stdout, nil))
	})
	if err != nil {
		return err
	}
	defer svc.close()
	cfg, log := svc.cfg, svc.log

	go cleanupLoop(ctx, svc)
	go rescanLoop(ctx, svc)
	tools := photos.FindTools()
	log.Info("photo tools", "vipsthumbnail", tools.Vips != "", "ffmpeg", tools.FFmpeg != "", "ffprobe", tools.FFprobe != "")
	go svc.jobs.Run(ctx, max(1, min(4, runtime.NumCPU()/2)))
	go svc.vault.RunCleanup(ctx)
	go func() {
		if err := svc.photos.Start(ctx); err != nil && ctx.Err() == nil {
			log.Error("photos: start failed", "err", err)
		}
	}()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           httpserver.New(cfg, svc.auth, svc.files, svc.notes, svc.photos, svc.vault, log).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	// Event streams and vault notifications never end on their own; close
	// them so Shutdown can finish.
	srv.RegisterOnShutdown(svc.files.Events.Close)
	srv.RegisterOnShutdown(svc.vault.CloseNotifications)
	errc := make(chan error, 1)
	go func() {
		log.Info("kumokeep listening", "addr", cfg.Addr, "base_url", cfg.BaseURL.String(), "version", version)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func cleanupLoop(ctx context.Context, svc *services) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	log := svc.log
	report := func(what string, n int64, err error) {
		if err != nil && ctx.Err() == nil {
			log.Error(what+" failed", "err", err)
		} else if n > 0 {
			log.Info(what, "count", n)
		}
	}
	for {
		n, err := svc.auth.CleanupExpiredSessions(ctx)
		report("removed expired sessions", n, err)
		n, err = svc.auth.CleanupExpiredDeviceTokens(ctx)
		report("removed expired device tokens", n, err)
		u, err := svc.files.CleanupExpiredUploads(ctx)
		report("removed expired uploads", int64(u), err)
		p, err := svc.files.PurgeExpiredTrash(ctx)
		report("purged expired trash", int64(p), err)
		j, err := svc.files.PruneJournal(ctx)
		report("pruned change journal", j.Compacted+j.Expired, err)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// rescanLoop picks up changes made to users' files outside KumoKeep: once at
// startup, every KUMOKEEP_RESCAN_INTERVAL, and on SIGHUP (for example right
// after copying files into the data directory).
func rescanLoop(ctx context.Context, svc *services) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	var tick <-chan time.Time
	if svc.cfg.RescanInterval > 0 {
		t := time.NewTicker(svc.cfg.RescanInterval)
		defer t.Stop()
		tick = t.C
	}
	for {
		start := time.Now()
		st, err := svc.files.RescanAll(ctx)
		if err != nil && ctx.Err() == nil {
			svc.log.Error("rescan failed", "err", err)
		} else if err == nil {
			level := slog.LevelDebug
			if st.Changed() || st.Skipped > 0 {
				level = slog.LevelInfo
			}
			svc.log.Log(ctx, level, "rescan finished", "added", st.Added, "updated", st.Updated, "removed", st.Removed,
				"skipped", st.Skipped, "took_ms", time.Since(start).Milliseconds())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-hup:
			svc.log.Info("rescan requested (SIGHUP)")
		}
	}
}

func admin(args []string) error {
	if len(args) > 0 && args[0] == "reset-two-step" {
		return resetTwoStep(args[1:])
	}
	if len(args) == 0 || args[0] != "create" {
		return errors.New("usage: kumokeep admin create --username NAME --email EMAIL [--role admin|user] [--locale en|it]\n" +
			"       kumokeep admin reset-two-step --username NAME")
	}
	fs := flag.NewFlagSet("admin create", flag.ExitOnError)
	username := fs.String("username", "", "username (required)")
	email := fs.String("email", "", "email address (required)")
	role := fs.String("role", auth.RoleAdmin, "role: admin or user")
	lang := fs.String("locale", locale.Default, "language: "+strings.Join(locale.Codes(), ", "))
	_ = fs.Parse(args[1:])
	if *username == "" || *email == "" {
		fs.Usage()
		os.Exit(2)
	}

	password, err := readPassword()
	if err != nil {
		return err
	}

	ctx := context.Background()
	svc, err := setup(ctx, func(*config.Config) *slog.Logger {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	})
	if err != nil {
		return err
	}
	defer svc.close()
	authSvc := svc.auth

	u, err := authSvc.CreateUser(ctx, auth.NewUser{Username: *username, Email: *email, Password: password, Role: *role, Locale: *lang})
	if err != nil {
		return err
	}
	authSvc.Audit(ctx, u.ID, "user.created_cli", auth.ClientMeta{IP: "cli"}, map[string]any{"role": u.Role})
	fmt.Printf("created %s %q (%s)\n", u.Role, u.Username, u.ID)
	return nil
}

// resetTwoStep removes a user's authenticator app, passkeys and recovery
// codes, so the password alone signs in again.
func resetTwoStep(args []string) error {
	fs := flag.NewFlagSet("admin reset-two-step", flag.ExitOnError)
	username := fs.String("username", "", "username (required)")
	_ = fs.Parse(args)
	if *username == "" {
		fs.Usage()
		os.Exit(2)
	}
	ctx := context.Background()
	svc, err := setup(ctx, func(*config.Config) *slog.Logger {
		return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	})
	if err != nil {
		return err
	}
	defer svc.close()
	u, err := svc.auth.UserByUsername(ctx, *username)
	if err != nil {
		return err
	}
	if err := svc.auth.ResetTwoStep(ctx, u.ID); err != nil {
		return err
	}
	svc.auth.Audit(ctx, u.ID, "two_step.reset_cli", auth.ClientMeta{IP: "cli"}, nil)
	fmt.Printf("two-step sign-in is off for %q; they can sign in with their password and set it up again\n", u.Username)
	return nil
}

// readPassword prompts twice on a terminal, or reads one line from a pipe.
// Passwords are never taken from flags or env vars, which leak via ps and logs.
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read password from stdin: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, "Password: ")
	p1, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repeat password: ")
	p2, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(p1) != string(p2) {
		return "", errors.New("passwords do not match")
	}
	return string(p1), nil
}
