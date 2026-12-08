package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/api"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/control"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/secrets"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/vault"
)

// Password vault backups: the daemon downloads the encrypted vault daily
// and keeps copies (internal/vault.Store). Restoring decrypts a backup
// locally and sends its items, re-encrypted for the current vault, back.
// See docs/ARCHITECTURE.md#password-backups.

const (
	// backupEvery is how old the newest backup may get.
	backupEvery = 24 * time.Hour
	// backupCheck: how often the daemon looks, and retries after a failure.
	backupCheck = time.Hour
	// backupNotAllowedRetry: the device lacks the permission; it only
	// changes with a new sign-in, which restarts the loop anyway.
	backupNotAllowedRetry = 24 * time.Hour
)

var (
	errVaultNotAllowed = errors.New("this computer may not back up the password vault; sign out and sign in again, and allow it")
	errVaultNoAccount  = errors.New("there's no password vault on the server for this account")
	errWrongPassword   = errors.New("wrong password")
	errVaultFormat     = errors.New("not a vault backup this version can read")
)

// vaultError turns API and vault errors into the ones above.
func vaultError(err error) error {
	var ae *api.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrWrongPassword), api.IsCode(err, "wrong_master_password"):
		return errWrongPassword
	case errors.Is(err, vault.ErrUnsupported):
		return fmt.Errorf("%w: %v", errVaultFormat, err)
	case api.IsCode(err, "insufficient_scope"):
		return errVaultNotAllowed
	case api.IsCode(err, "not_found"):
		return errVaultNoAccount
	case errors.Is(err, api.ErrSignedOut), errors.Is(err, secrets.ErrKeyringUnavailable), errors.As(err, &ae), errors.Is(err, context.Canceled):
		return err
	}
	var ce *control.Error
	if errors.As(err, &ce) {
		return err
	}
	if _, isPath := err.(*os.PathError); isPath {
		return err
	}
	return &control.Error{Code: control.CodeOffline, Message: err.Error()}
}

func vaultStore(p config.Paths) vault.Store { return vault.Store{Dir: p.VaultBackups()} }

// backupVault downloads a backup, checks it is one, saves it and prunes
// old ones.
func backupVault(ctx context.Context, c *api.Client, store vault.Store) (vault.File, error) {
	data, err := c.VaultBackup(ctx)
	if err != nil {
		return vault.File{}, vaultError(err)
	}
	if _, err := vault.Parse(data); err != nil {
		return vault.File{}, vaultError(err)
	}
	f, err := store.Save(data, time.Now())
	if err != nil {
		return vault.File{}, err
	}
	_, err = store.Prune(time.Now())
	return f, err
}

func readBackup(path string) (*vault.Backup, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := vault.Parse(data)
	return b, vaultError(err)
}

// restoreVault adds a backup's items to the current vault: the backup is
// opened with the password it was made under, the current vault (fetched
// now) with the current one, and the items re-encrypted from one to the
// other. Items in the backup's trash stay out; shared items come back as
// personal ones.
func restoreVault(ctx context.Context, c *api.Client, p control.VaultRestoreParams) (control.VaultRestoreResult, error) {
	b, err := readBackup(p.Backup)
	if err != nil {
		return control.VaultRestoreResult{}, err
	}
	from, err := b.Open(p.BackupPassword)
	if err != nil {
		return control.VaultRestoreResult{}, vaultError(err)
	}
	data, err := c.VaultBackup(ctx)
	if err != nil {
		return control.VaultRestoreResult{}, vaultError(err)
	}
	cur, err := vault.Parse(data)
	if err != nil {
		return control.VaultRestoreResult{}, vaultError(err)
	}
	to, err := cur.Open(p.CurrentPassword)
	if err != nil {
		return control.VaultRestoreResult{}, vaultError(err)
	}
	imp, problems := from.RestoreTo(to)
	res := control.VaultRestoreResult{Items: len(imp.Ciphers), Folders: len(imp.Folders)}
	for _, pr := range problems {
		res.Problems = append(res.Problems, pr.ID+": "+pr.Err)
	}
	if len(imp.Ciphers)+len(imp.Folders) > 0 {
		if err := c.VaultRestore(ctx, to.Hash, imp); err != nil {
			return control.VaultRestoreResult{}, vaultError(err)
		}
	}
	return res, nil
}

func toControlFiles(store vault.Store) (control.VaultBackups, error) {
	files, err := store.List()
	if err != nil {
		return control.VaultBackups{}, err
	}
	out := control.VaultBackups{Dir: store.Dir, Files: make([]control.VaultFile, len(files))}
	for i, f := range files {
		out.Files[i] = control.VaultFile(f)
	}
	return out, nil
}

// vaultLoop backs the vault up while signed in, when the newest backup is
// a day old.
func (d *daemon) vaultLoop(ctx context.Context) {
	store := vaultStore(d.paths)
	for ctx.Err() == nil {
		d.mu.Lock()
		eng, changed := d.eng, d.engChanged
		d.mu.Unlock()
		if eng == nil {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			}
			continue
		}
		wait := backupCheck
		if due(store) {
			switch _, err := d.backupNow(ctx, eng.API); {
			case errors.Is(err, errVaultNotAllowed), errors.Is(err, errVaultNoAccount):
				wait = backupNotAllowedRetry
			case errors.Is(err, secrets.ErrKeyringUnavailable):
				wait = time.Minute // until the desktop unlocks it
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-time.After(wait):
		}
	}
}

func due(store vault.Store) bool {
	files, err := store.List()
	return err != nil || len(files) == 0 || time.Since(files[0].Time) >= backupEvery
}

// backupNow runs one backup and records the outcome for the status.
func (d *daemon) backupNow(ctx context.Context, c *api.Client) (vault.File, error) {
	d.vaultMu.Lock()
	defer d.vaultMu.Unlock()
	d.mu.Lock()
	d.vaultBacking = true
	d.mu.Unlock()
	d.notify()
	f, err := backupVault(ctx, c, vaultStore(d.paths))
	d.mu.Lock()
	d.vaultBacking, d.vaultErr = false, nil
	if err != nil && ctx.Err() == nil {
		d.vaultErr = toControl(err)
	}
	d.mu.Unlock()
	d.notify()
	switch {
	case err == nil:
		d.log.Info("password vault backed up", "file", f.Path)
	case errors.Is(err, errVaultNotAllowed):
		d.log.Info("password vault backups aren't allowed for this computer; sign in again and allow them to turn them on")
	case errors.Is(err, errVaultNoAccount):
		d.log.Debug("no password vault to back up")
	case ctx.Err() == nil:
		d.log.Warn("password vault backup failed", "err", err)
	}
	return f, err
}

// vaultStatus is the status's vault part; d.mu is held.
func (d *daemon) vaultStatus() *control.Vault {
	v := &control.Vault{Backing: d.vaultBacking, Error: d.vaultErr}
	if files, err := vaultStore(d.paths).List(); err == nil && len(files) > 0 {
		v.LastBackup = files[0].Time
	}
	if v.Error != nil && v.Error.Code == control.CodeVaultNoAccount && v.LastBackup.IsZero() {
		v.Error = nil // nothing to back up: not a problem
	}
	return v
}
