package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
)

// Backups for the desktop client: everything the user can see, still
// encrypted, with what it takes to open it with the master password (the
// key derivation settings, the wrapped user key and private key, and each
// shared vault's key wrapped with the user's public key). The client
// decrypts locally; see docs/ARCHITECTURE.md#password-backups.

// BackupFormat names the file, so the client can tell it from other JSON.
const BackupFormat = "kumokeep-vault-backup"

// Backup returns the user's vault as a backup file (JSON).
func (s *Service) Backup(ctx context.Context, userID string) ([]byte, error) {
	a, err := s.accountByUser(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoVault
	}
	if err != nil {
		return nil, err
	}
	folders, err := s.folders(ctx, userID)
	if err != nil {
		return nil, err
	}
	ciphers, err := s.ciphers(ctx, userID)
	if err != nil {
		return nil, err
	}
	ms, err := s.memberships(ctx, s.db, userID, true)
	if err != nil {
		return nil, err
	}
	collections, err := s.collectionsFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	orgs := make([]map[string]any, len(ms))
	for i, m := range ms {
		orgs[i] = map[string]any{"id": m.OrgID, "name": m.OrgName, "key": m.Key}
	}
	folderJSON := make([]any, len(folders))
	for i, f := range folders {
		folderJSON[i] = f.json()
	}
	cipherJSON := make([]any, len(ciphers))
	for i, c := range ciphers {
		cipherJSON[i] = c.json()
	}
	k := map[string]any{"type": a.Kdf, "iterations": a.KdfIterations, "memory": nil, "parallelism": nil}
	if a.KdfMemory.Valid {
		k["memory"] = a.KdfMemory.Int64
	}
	if a.KdfParallelism.Valid {
		k["parallelism"] = a.KdfParallelism.Int64
	}
	return json.Marshal(map[string]any{
		"format": BackupFormat, "version": 1, "created_at": s.now().UTC().Format(time.RFC3339),
		"email": a.Email, "kdf": k, "user_key": a.UserKey, "private_key": a.PrivateKey,
		"orgs": orgs, "folders": folderJSON, "collections": collections, "ciphers": cipherJSON,
	})
}

// Import is a batch of new personal items and folders, as the apps send
// it to POST /ciphers/import.
type Import struct {
	Ciphers []map[string]json.RawMessage `json:"ciphers"`
	Folders []struct {
		Name string `json:"name"`
	} `json:"folders"`
	Relationships []struct {
		Key   int `json:"key"`   // index into ciphers
		Value int `json:"value"` // index into folders
	} `json:"folderRelationships"`
}

// importItems adds the items and folders in one transaction.
func (s *Service) importItems(ctx context.Context, userID string, req Import) error {
	if len(req.Ciphers) > 10_000 || len(req.Folders) > 1_000 {
		return badRequest("Import at most 10,000 items and 1,000 folders at once.")
	}
	return s.inTx(ctx, userID, func(tx *sql.Tx) error {
		folderIDs := make([]string, len(req.Folders))
		for i, f := range req.Folders {
			nf, err := s.createFolder(ctx, tx, userID, f.Name)
			if err != nil {
				return err
			}
			folderIDs[i] = nf.ID
		}
		folderOf := map[int]string{}
		for _, rel := range req.Relationships {
			if rel.Value >= 0 && rel.Value < len(folderIDs) {
				folderOf[rel.Key] = folderIDs[rel.Value]
			}
		}
		for i, raw := range req.Ciphers {
			in, err := parseCipher(raw)
			if err != nil {
				return err
			}
			if in.OrgID != "" {
				return badRequest("Import into a shared vault isn't supported. Import to your own vault, then share the items.")
			}
			if f, ok := folderOf[i]; ok {
				in.FolderID = f
			} // else an existing folder the item names (checked on insert), or none
			if _, err := s.insertCipher(ctx, tx, userID, in); err != nil {
				return err
			}
		}
		return nil
	})
}

// Restore adds items from a backup, re-encrypted by the desktop client
// with the current user key, to the user's vault. The master password
// (its hash) proves the client may write to the vault.
func (s *Service) Restore(ctx context.Context, userID, hash string, req Import) error {
	if _, err := s.checkMasterPassword(ctx, userID, hash); err != nil {
		return err
	}
	if err := s.importItems(ctx, userID, req); err != nil {
		return webError(err)
	}
	s.pushUser(userID, "", syncVault)
	return nil
}

// webError turns the apps' error responses into the web API's codes.
func webError(err error) error {
	var ae *apiError
	if !errors.As(err, &ae) {
		return err
	}
	switch ae.status {
	case http.StatusNotFound:
		return apperr.New("not_found", ae.message)
	case http.StatusRequestEntityTooLarge:
		return apperr.New("too_large", ae.message)
	}
	return apperr.New("bad_request", ae.message)
}
