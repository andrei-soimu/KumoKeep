package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

// The password vault's backup endpoints (the vault.backup permission).

// maxVaultBackup bounds a backup download.
const maxVaultBackup = 256 << 20

// VaultBackup downloads the user's vault, still encrypted, as a backup
// file. Without the permission the error is "insufficient_scope"; without
// a vault, "not_found".
func (c *Client) VaultBackup(ctx context.Context) ([]byte, error) {
	resp, err := c.do(ctx, c.stream, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, "GET", c.base+"/api/v1/vault/backup", nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, readError(resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxVaultBackup))
}

// VaultRestore adds items, encrypted for the current vault, to it: imp is
// the import ({ciphers, folders, folderRelationships}); hash proves the
// current master password.
func (c *Client) VaultRestore(ctx context.Context, hash string, imp any) error {
	b, err := json.Marshal(imp)
	if err != nil {
		return err
	}
	var body map[string]any
	if err := json.Unmarshal(b, &body); err != nil {
		return err
	}
	body["master_password_hash"] = hash
	return c.jsonCall(ctx, "POST", "/vault/restore", nil, body, nil)
}
