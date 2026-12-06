package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/i18n"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/vault"
)

// Password vault backups. The daemon makes them and restores them (it has
// the sign-in); exports are decrypted here, in the app, and never leave
// this computer.

const codeFileExists = "file_exists"

// callLong is call with a longer timeout, for requests that derive keys or
// move a whole vault.
func (a *App) callLong(method string, params, out any) error {
	a.mu.Lock()
	c := a.client
	a.mu.Unlock()
	if c == nil {
		return &control.Error{Code: codeDaemonStopped}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	err := c.Call(ctx, method, params, out)
	if errors.Is(err, control.ErrClosed) {
		return &control.Error{Code: codeDaemonStopped}
	}
	return err
}

func (a *App) VaultBackups() (control.VaultBackups, error) {
	var out control.VaultBackups
	err := a.call(control.MethodVaultBackups, nil, &out)
	return out, err
}

func (a *App) VaultBackupNow() (control.VaultFile, error) {
	var f control.VaultFile
	err := a.callLong(control.MethodVaultBackup, nil, &f)
	return f, err
}

func (a *App) VaultRestore(backup, backupPassword, currentPassword string) (control.VaultRestoreResult, error) {
	if currentPassword == "" {
		currentPassword = backupPassword
	}
	var res control.VaultRestoreResult
	err := a.callLong(control.MethodVaultRestore, control.VaultRestoreParams{
		Backup: backup, BackupPassword: backupPassword, CurrentPassword: currentPassword,
	}, &res)
	return res, err
}

// VaultExportResult is an export's outcome; Path is empty if the user
// cancelled choosing where to save it.
type VaultExportResult struct {
	Path     string   `json:"path"`
	Items    int      `json:"items"`
	Folders  int      `json:"folders"`
	Problems []string `json:"problems,omitempty"`
}

// VaultExport decrypts a backup into an import file for the apps, at a
// place the user picks; password-protected unless exportPassword is empty.
// The master password is checked before asking where to save.
func (a *App) VaultExport(backup, masterPassword, exportPassword string) (VaultExportResult, error) {
	if err := a.checkBackupPassword(backup, masterPassword); err != nil {
		return VaultExportResult{}, err
	}
	home, _ := os.UserHomeDir()
	out, err := a.app.Dialog.SaveFile().
		SetMessage(i18n.T("app_vault_export_title")).
		SetFilename("kumokeep-vault-export-" + time.Now().Format("2006-01-02") + ".json").
		SetDirectory(home).
		CanCreateDirectories(true).
		AttachToWindow(a.window).
		PromptForSingleSelection()
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "cancel") || err == nil && out == "" {
		return VaultExportResult{}, nil
	}
	if err != nil {
		return VaultExportResult{}, err
	}
	res, err := vault.ExportFile(backup, masterPassword, out, exportPassword)
	if err != nil {
		return VaultExportResult{}, vaultError(err)
	}
	r := VaultExportResult{Path: out, Items: res.Items, Folders: res.Folders}
	for _, p := range res.Problems {
		r.Problems = append(r.Problems, p.ID+": "+p.Err)
	}
	return r, nil
}

func (a *App) checkBackupPassword(backup, password string) error {
	data, err := os.ReadFile(backup)
	if err != nil {
		return vaultError(err)
	}
	b, err := vault.Parse(data)
	if err != nil {
		return vaultError(err)
	}
	_, err = b.Open(password)
	return vaultError(err)
}

func vaultError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrWrongPassword):
		return &control.Error{Code: control.CodeWrongPassword}
	case errors.Is(err, vault.ErrUnsupported):
		return &control.Error{Code: control.CodeVaultFormat, Message: err.Error()}
	case errors.Is(err, vault.ErrExists):
		return &control.Error{Code: codeFileExists}
	}
	return &control.Error{Code: control.CodeInternal, Message: err.Error()}
}
