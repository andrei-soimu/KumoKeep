package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/vault"
)

var (
	errPasswordsDiffer = errors.New("the passwords don't match")
	errFileExists      = errors.New("the file already exists")
	errNoBackups       = errors.New("no vault backups on this computer yet")
)

// cmdVault: kumokeep-sync vault [backup | export <file> | restore].
func cmdVault(ctx context.Context, args []string) error {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "", "status", "list":
		return cmdVaultList(ctx, os.Stdout)
	case "backup":
		return cmdVaultBackup(ctx)
	case "export":
		return cmdVaultExport(args)
	case "restore":
		return cmdVaultRestore(ctx, args)
	}
	return errUsage
}

func cmdVaultList(ctx context.Context, w io.Writer) error {
	e, err := load()
	if err != nil {
		return err
	}
	files, err := vaultStore(e.paths).List()
	if err != nil {
		return err
	}
	if len(files) == 0 {
		fmt.Fprintln(w, i18n.T("vault_none"))
	} else {
		fmt.Fprintln(w, i18n.T("vault_dir", map[string]any{"Dir": tildify(e.paths.VaultBackups())}))
		for _, f := range files {
			fmt.Fprintf(w, "  %s  %s  %s\n", f.Time.Local().Format("2006-01-02 15:04"), humanSize(f.Size), filepath.Base(f.Path))
		}
	}
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		var st control.Status
		if err := c.Call(ctx, control.MethodStatus, nil, &st); err == nil && st.Vault != nil && st.Vault.Error != nil {
			fmt.Fprintln(w, i18n.T("vault_last_error", map[string]any{"Detail": describe(st.Vault.Error)}))
		}
	}
	return nil
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f kB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func cmdVaultBackup(ctx context.Context) error {
	e, err := load()
	if err != nil {
		return err
	}
	var f control.VaultFile
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		if err := c.Call(ctx, control.MethodVaultBackup, nil, &f); err != nil {
			return err
		}
	} else {
		unlock, err := e.lock()
		if err != nil {
			return err
		}
		defer unlock()
		client, _, err := e.client()
		if err != nil {
			return err
		}
		vf, err := backupVault(ctx, client, vaultStore(e.paths))
		if err != nil {
			return err
		}
		f = control.VaultFile(vf)
	}
	fmt.Println(i18n.T("vault_backed_up", map[string]any{"Path": tildify(f.Path)}))
	return nil
}

// pickBackup returns the backup file to use: the one given, or the newest.
func pickBackup(e *env, given string) (string, error) {
	if given != "" {
		return filepath.Abs(given)
	}
	files, err := vaultStore(e.paths).List()
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errNoBackups
	}
	fmt.Fprintln(os.Stderr, i18n.T("vault_using", map[string]any{"When": files[0].Time.Local().Format("2006-01-02 15:04")}))
	return files[0].Path, nil
}

func cmdVaultExport(args []string) error {
	fs := flag.NewFlagSet("vault export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	from := fs.String("backup", "", "")
	plain := fs.Bool("plain", false, "")
	if err := fs.Parse(reorder(args)); err != nil || fs.NArg() != 1 {
		return errUsage
	}
	out := fs.Arg(0)
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("%w: %s", errFileExists, out)
	}
	e, err := load()
	if err != nil {
		return err
	}
	path, err := pickBackup(e, *from)
	if err != nil {
		return err
	}
	master, err := readPassword(i18n.T("vault_prompt_master"))
	if err != nil {
		return err
	}
	exportPassword := ""
	if !*plain {
		if exportPassword, err = newPassword(); err != nil {
			return err
		}
	}
	res, err := vault.ExportFile(path, master, out, exportPassword)
	if errors.Is(err, vault.ErrExists) {
		return fmt.Errorf("%w: %s", errFileExists, out)
	}
	if err != nil {
		return vaultError(err)
	}
	for _, p := range res.Problems {
		fmt.Fprintln(os.Stderr, "  ! "+i18n.T("vault_problem", map[string]any{"Detail": p.ID + ": " + p.Err}))
	}
	fmt.Println(i18n.T("vault_exported", map[string]any{"Items": res.Items, "Folders": res.Folders, "Path": tildify(out)}))
	if *plain {
		fmt.Println(i18n.T("vault_export_plain_warning"))
	}
	return nil
}

func cmdVaultRestore(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("vault restore", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	from := fs.String("backup", "", "")
	if err := fs.Parse(reorder(args)); err != nil || fs.NArg() != 0 {
		return errUsage
	}
	e, err := load()
	if err != nil {
		return err
	}
	path, err := pickBackup(e, *from)
	if err != nil {
		return err
	}
	p := control.VaultRestoreParams{Backup: path}
	if p.BackupPassword, err = readPassword(i18n.T("vault_prompt_master")); err != nil {
		return err
	}
	if p.CurrentPassword, err = readPassword(i18n.T("vault_prompt_current")); err != nil {
		return err
	}
	if p.CurrentPassword == "" {
		p.CurrentPassword = p.BackupPassword
	}
	var res control.VaultRestoreResult
	if c := e.daemon(ctx); c != nil {
		defer c.Close()
		err = c.Call(ctx, control.MethodVaultRestore, p, &res)
	} else {
		unlock, lerr := e.lock()
		if lerr != nil {
			return lerr
		}
		defer unlock()
		client, _, cerr := e.client()
		if cerr != nil {
			return cerr
		}
		res, err = restoreVault(ctx, client, p)
	}
	if err != nil {
		return err
	}
	for _, pr := range res.Problems {
		fmt.Fprintln(os.Stderr, "  ! "+i18n.T("vault_problem", map[string]any{"Detail": pr}))
	}
	fmt.Println(i18n.T("vault_restored", map[string]any{"Items": res.Items, "Folders": res.Folders}))
	return nil
}

var stdinLines *bufio.Reader

// readPassword asks for a password without echoing it; without a terminal
// it reads a line from standard input (for scripts).
func readPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	if stdinLines == nil {
		stdinLines = bufio.NewReader(os.Stdin)
	}
	line, err := stdinLines.ReadString('\n')
	fmt.Fprintln(os.Stderr)
	if err != nil && (line == "" || !errors.Is(err, io.EOF)) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// newPassword asks for a password twice.
func newPassword() (string, error) {
	for {
		a, err := readPassword(i18n.T("vault_prompt_export"))
		if err != nil {
			return "", err
		}
		if a == "" {
			continue
		}
		b, err := readPassword(i18n.T("vault_prompt_export_again"))
		if err != nil {
			return "", err
		}
		if a != b {
			return "", errPasswordsDiffer
		}
		return a, nil
	}
}

// lastBackupLine is the vault line of "status".
func lastBackupLine(v *control.Vault) string {
	switch {
	case v == nil:
		return ""
	case v.Error != nil:
		return i18n.T("vault_status_failed", map[string]any{"Detail": describe(v.Error)})
	case v.LastBackup.IsZero():
		return ""
	}
	return i18n.T("vault_status_last", map[string]any{"When": ago(time.Since(v.LastBackup))})
}
