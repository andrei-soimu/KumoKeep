package vault

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/andrei-soimu/KumoKeep/server/internal/auth"
)

// Handler serves everything under /vault.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	id := func(p string) string { return Prefix + "/identity" + p }
	api := func(p string) string { return Prefix + "/api" + p }
	a := s.authenticate

	mux.HandleFunc("POST "+id("/accounts/prelogin"), s.handlePrelogin)
	mux.HandleFunc("POST "+id("/accounts/prelogin/password"), s.handlePrelogin)
	mux.HandleFunc("POST "+api("/accounts/prelogin"), s.handlePrelogin)
	mux.HandleFunc("POST "+id("/accounts/register/send-verification-email"), s.handleRegisterStart)
	mux.HandleFunc("POST "+id("/accounts/register/finish"), s.handleRegister)
	mux.HandleFunc("POST "+id("/accounts/register"), s.handleRegister)
	mux.HandleFunc("POST "+api("/accounts/register"), s.handleRegister)
	mux.HandleFunc("POST "+id("/connect/token"), s.handleToken)

	mux.HandleFunc("GET "+api("/config"), s.handleConfig)
	mux.HandleFunc("GET "+api("/alive"), s.handleNow)
	mux.HandleFunc("GET "+api("/now"), s.handleNow)
	mux.HandleFunc("GET "+api("/devices/knowndevice"), s.handleKnownDevice)

	mux.HandleFunc("GET "+api("/accounts/profile"), a(s.handleProfile))
	mux.HandleFunc("PUT "+api("/accounts/profile"), a(s.handleUpdateProfile))
	mux.HandleFunc("POST "+api("/accounts/profile"), a(s.handleUpdateProfile))
	mux.HandleFunc("GET "+api("/accounts/revision-date"), a(s.handleRevisionDate))
	mux.HandleFunc("POST "+api("/accounts/verify-password"), a(s.handleVerifyPassword))
	mux.HandleFunc("POST "+api("/accounts/key-management/user-key-id"), a(s.handleUserKeyID))
	mux.HandleFunc("GET "+api("/sync"), a(s.handleSync))
	mux.HandleFunc("GET "+api("/settings/domains"), a(s.handleDomains))
	mux.HandleFunc("PUT "+api("/settings/domains"), a(s.handleDomains))
	mux.HandleFunc("POST "+api("/settings/domains"), a(s.handleDomains))
	mux.HandleFunc("GET "+api("/devices"), a(s.handleDevices))
	mux.HandleFunc("GET "+api("/devices/identifier/{id}"), a(s.handleDeviceByIdentifier))
	mux.HandleFunc("PUT "+api("/devices/identifier/{id}/token"), a(s.handleOK))
	mux.HandleFunc("PUT "+api("/devices/identifier/{id}/clear-token"), a(s.handleOK))
	for _, p := range []string{"/sends", "/emergency-access/trusted", "/emergency-access/granted",
		"/auth-requests", "/two-factor"} {
		mux.HandleFunc("GET "+api(p), a(s.handleEmptyList))
	}

	mux.HandleFunc("POST "+api("/ciphers/{id}/attachment/v2"), a(s.handleCreateAttachment))
	mux.HandleFunc("POST "+api("/ciphers/{id}/attachment"), a(s.handleLegacyAttachment))
	mux.HandleFunc("POST "+api("/ciphers/{id}/attachment/{aid}"), a(s.handleUploadAttachment))
	mux.HandleFunc("GET "+api("/ciphers/{id}/attachment/{aid}"), a(s.handleGetAttachment))
	mux.HandleFunc("DELETE "+api("/ciphers/{id}/attachment/{aid}"), a(s.handleDeleteAttachment))
	mux.HandleFunc("POST "+api("/ciphers/{id}/attachment/{aid}/delete"), a(s.handleDeleteAttachment))
	mux.HandleFunc("GET "+Prefix+"/attachments/{cid}/{aid}", s.handleDownload)

	mux.HandleFunc("GET "+api("/collections"), a(s.handleCollections))
	mux.HandleFunc("GET "+api("/organizations/{id}"), a(s.handleOrg))
	mux.HandleFunc("GET "+api("/organizations/{id}/keys"), a(s.handleOrgKeys))
	mux.HandleFunc("POST "+api("/organizations/{id}/leave"), a(s.handleLeave))
	mux.HandleFunc("PUT "+api("/ciphers/share"), a(s.handleShareMany))
	mux.HandleFunc("POST "+api("/ciphers/share"), a(s.handleShareMany))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/share"), a(s.handleShare))
	mux.HandleFunc("POST "+api("/ciphers/{id}/share"), a(s.handleShare))
	for _, p := range []string{"collections", "shared-folders"} {
		mux.HandleFunc("PUT "+api("/ciphers/{id}/"+p), a(s.handleCipherCollections(false)))
		mux.HandleFunc("POST "+api("/ciphers/{id}/"+p), a(s.handleCipherCollections(false)))
		mux.HandleFunc("PUT "+api("/ciphers/{id}/"+p+"_v2"), a(s.handleCipherCollections(true)))
		mux.HandleFunc("POST "+api("/ciphers/{id}/"+p+"_v2"), a(s.handleCipherCollections(true)))
	}

	mux.HandleFunc("GET "+api("/ciphers"), a(s.handleListCiphers))
	mux.HandleFunc("POST "+api("/ciphers"), a(s.handleCreateCipher))
	mux.HandleFunc("POST "+api("/ciphers/create"), a(s.handleCreateCipher))
	mux.HandleFunc("POST "+api("/ciphers/import"), a(s.handleImport))
	mux.HandleFunc("POST "+api("/ciphers/purge"), a(s.handlePurge))
	mux.HandleFunc("PUT "+api("/ciphers/move"), a(s.handleMove))
	mux.HandleFunc("PUT "+api("/ciphers/archive"), a(s.handleArchive(true)))
	mux.HandleFunc("PUT "+api("/ciphers/unarchive"), a(s.handleArchive(false)))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/archive"), a(s.handleArchive(true)))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/unarchive"), a(s.handleArchive(false)))
	mux.HandleFunc("POST "+api("/ciphers/move"), a(s.handleMove))
	mux.HandleFunc("PUT "+api("/ciphers/delete"), a(s.handleBulk(softDelete)))
	mux.HandleFunc("POST "+api("/ciphers/delete"), a(s.handleBulk(hardDelete)))
	mux.HandleFunc("DELETE "+api("/ciphers"), a(s.handleBulk(hardDelete)))
	mux.HandleFunc("PUT "+api("/ciphers/restore"), a(s.handleBulk(restore)))
	mux.HandleFunc("GET "+api("/ciphers/{id}"), a(s.handleGetCipher))
	mux.HandleFunc("GET "+api("/ciphers/{id}/details"), a(s.handleGetCipher))
	mux.HandleFunc("PUT "+api("/ciphers/{id}"), a(s.handleUpdateCipher))
	mux.HandleFunc("POST "+api("/ciphers/{id}"), a(s.handleUpdateCipher))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/partial"), a(s.handlePartial))
	mux.HandleFunc("POST "+api("/ciphers/{id}/partial"), a(s.handlePartial))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/delete"), a(s.handleOne(softDelete)))
	mux.HandleFunc("DELETE "+api("/ciphers/{id}"), a(s.handleOne(hardDelete)))
	mux.HandleFunc("POST "+api("/ciphers/{id}/delete"), a(s.handleOne(hardDelete)))
	mux.HandleFunc("PUT "+api("/ciphers/{id}/restore"), a(s.handleOne(restore)))

	mux.HandleFunc("GET "+api("/folders"), a(s.handleListFolders))
	mux.HandleFunc("POST "+api("/folders"), a(s.handleCreateFolder))
	mux.HandleFunc("GET "+api("/folders/{id}"), a(s.handleGetFolder))
	mux.HandleFunc("PUT "+api("/folders/{id}"), a(s.handleUpdateFolder))
	mux.HandleFunc("POST "+api("/folders/{id}"), a(s.handleUpdateFolder))
	mux.HandleFunc("DELETE "+api("/folders/{id}"), a(s.handleDeleteFolder))
	mux.HandleFunc("POST "+api("/folders/{id}/delete"), a(s.handleDeleteFolder))

	mux.HandleFunc("GET "+Prefix+"/notifications/hub", s.handleHub)

	// Not supported: site icons (apps show a generic one; fetching icons
	// would tell the server, and other sites, which sites you use).
	mux.HandleFunc(Prefix+"/", func(w http.ResponseWriter, r *http.Request) { s.fail(w, r, errNotFound) })

	return cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	}))
}

func list(items []any) map[string]any {
	if items == nil {
		items = []any{}
	}
	return map[string]any{"data": items, "object": "list", "continuationToken": nil}
}

func (s *Service) handleOK(w http.ResponseWriter, r *http.Request, _ authed) {
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Service) handleEmptyList(w http.ResponseWriter, r *http.Request, _ authed) {
	writeJSON(w, http.StatusOK, list(nil))
}

func (s *Service) handleNow(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, date(s.now().UnixMilli()))
}

// serverVersion is the protocol version the apps should assume. They turn
// features on by it, so it tracks what this server supports.
const serverVersion = "2026.6.0"

func (s *Service) handleConfig(w http.ResponseWriter, r *http.Request) {
	base := s.baseURL.String() + Prefix
	writeJSON(w, http.StatusOK, map[string]any{
		"version": serverVersion,
		"gitHash": nil,
		"server":  map[string]any{"name": "KumoKeep", "url": "https://github.com/andrei-soimu/KumoKeep"},
		"settings": map[string]any{
			"disableUserRegistration":         false,
			"suppressOnboardingInterstitials": true,
		},
		"environment": map[string]any{
			"vault": base, "api": base + "/api", "identity": base + "/identity",
			"notifications": base + "/notifications", "sso": "", "cloudRegion": nil,
		},
		"push":          map[string]any{"pushTechnology": 0, "vapidPublicKey": nil},
		"featureStates": map[string]any{},
		"communication": nil,
		"object":        "config",
	})
}

func (s *Service) profileJSON(a *account, orgs []any) map[string]any {
	if orgs == nil {
		orgs = []any{}
	}
	return map[string]any{
		"_status": 0, "id": a.UserID, "name": a.Name, "email": a.Email, "emailVerified": true,
		"premium": true, "premiumFromOrganization": false, "masterPasswordHint": nil, "culture": "en-US",
		"twoFactorEnabled": a.TwoFactor, "key": a.UserKey, "privateKey": a.PrivateKey, "accountKeys": accountKeys(a),
		"securityStamp": a.SecurityStamp, "organizations": orgs, "organizationsNew": orgs, // newer apps read this one first
		"providers": []any{}, "providerOrganizations": []any{}, "forcePasswordReset": false, "avatarColor": nil,
		"usesKeyConnector": false, "creationDate": date(a.CreatedAt), "object": "profile",
	}
}

func (s *Service) writeProfile(w http.ResponseWriter, r *http.Request, a *account) {
	orgs, err := s.profileOrgs(r.Context(), a.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.profileJSON(a, orgs))
}

func (s *Service) handleProfile(w http.ResponseWriter, r *http.Request, au authed) {
	s.writeProfile(w, r, au.Account)
}

func (s *Service) handleUpdateProfile(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	name := clip(strings.TrimSpace(req.Name), 100)
	if name == "" {
		s.fail(w, r, badRequest("A name is required."))
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE vault_accounts SET name = ?, updated_at = ? WHERE user_id = ?`,
		name, s.now().UnixMilli(), au.Account.UserID); err != nil {
		s.fail(w, r, err)
		return
	}
	au.Account.Name = name
	s.writeProfile(w, r, au.Account)
}

func (s *Service) handleRevisionDate(w http.ResponseWriter, r *http.Request, au authed) {
	writeJSON(w, http.StatusOK, au.Account.RevisionMs)
}

// handleVerifyPassword confirms the master password (apps ask before an
// export, for example).
func (s *Service) handleVerifyPassword(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Hash string `json:"masterPasswordHash"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.checkPassword(au.Account, req.Hash); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "masterPasswordPolicy"})
}

// handleUserKeyID records the apps' id for the user key, once: accounts
// made by older apps get one this way after their first sign-in. Later it
// would change only with the key itself.
func (s *Service) handleUserKeyID(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		ID string `json:"userKeyId"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if !validKeyID(req.ID) {
		s.fail(w, r, badRequest("Invalid key id."))
		return
	}
	err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE vault_accounts SET key_id = ?, updated_at = ? WHERE user_id = ? AND key_id IS NULL`,
			req.ID, s.now().UnixMilli(), au.Account.UserID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return badRequest("The user key id is already set.")
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

func (s *Service) checkPassword(a *account, hash string) error {
	if !s.loginByAccount.allow(a.Email) {
		return errRateLimited
	}
	ok, _, err := auth.VerifyPassword(hash, a.PasswordHash)
	if err != nil || !ok {
		return badRequest("Invalid master password.")
	}
	s.loginByAccount.reset(a.Email)
	return nil
}

func domains() map[string]any {
	return map[string]any{"equivalentDomains": []any{}, "globalEquivalentDomains": []any{}, "object": "domains"}
}

func (s *Service) handleDomains(w http.ResponseWriter, r *http.Request, _ authed) {
	writeJSON(w, http.StatusOK, domains())
}

func (s *Service) handleDevices(w http.ResponseWriter, r *http.Request, au authed) {
	devices, err := s.devices(r.Context(), au.Account.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out []any
	for _, d := range devices {
		out = append(out, d.json())
	}
	writeJSON(w, http.StatusOK, list(out))
}

// handleDeviceByIdentifier is how the apps find their own entry on their
// Devices page.
func (s *Service) handleDeviceByIdentifier(w http.ResponseWriter, r *http.Request, au authed) {
	d, err := scanDevice(s.db.QueryRowContext(r.Context(),
		`SELECT `+deviceColumns+` FROM vault_devices WHERE user_id = ? AND identifier = ?`,
		au.Account.UserID, r.PathValue("id")))
	if errors.Is(err, sql.ErrNoRows) {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d.json())
}

// json is a device as the apps' Devices page reads it. Devices are never
// trusted (no login with device), so there are no device keys.
func (d device) json() map[string]any {
	return map[string]any{
		"id": d.ID, "userId": d.UserID, "name": d.Name, "type": d.Type, "identifier": d.Identifier,
		"creationDate": date(d.CreatedAt), "revisionDate": date(d.LastSeenAt),
		"lastActivityDate": date(d.LastSeenAt), "isTrusted": false,
		"encryptedUserKey": nil, "encryptedPublicKey": nil, "devicePendingAuthRequest": nil,
		"object": "device",
	}
}

func (s *Service) devices(ctx context.Context, userID string) ([]device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceColumns+` FROM vault_devices WHERE user_id = ? ORDER BY last_seen_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// handleSync is everything an app needs, in one response.
func (s *Service) handleSync(w http.ResponseWriter, r *http.Request, au authed) {
	ctx := r.Context()
	a := au.Account
	folders, err := s.folders(ctx, a.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ciphers, err := s.ciphers(ctx, a.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	orgs, err := s.profileOrgs(ctx, a.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	collections, err := s.collectionsFor(ctx, a.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var folderJSON, cipherJSON []any
	for _, f := range folders {
		folderJSON = append(folderJSON, f.json())
	}
	for _, c := range ciphers {
		cipherJSON = append(cipherJSON, c.json())
	}
	if folderJSON == nil {
		folderJSON = []any{}
	}
	if cipherJSON == nil {
		cipherJSON = []any{}
	}
	var dom any
	if !strings.EqualFold(r.URL.Query().Get("excludeDomains"), "true") {
		dom = domains()
	}
	k := kdfJSON(a.Kdf, a.KdfIterations, a.KdfMemory, a.KdfParallelism)
	unlock := map[string]any{
		"kdf": map[string]any{
			"kdfType": a.Kdf, "iterations": a.KdfIterations, "memory": k["kdfMemory"], "parallelism": k["kdfParallelism"],
		},
		"masterKeyEncryptedUserKey": a.UserKey, "masterKeyWrappedUserKey": a.UserKey, "salt": a.Email,
		"containedKeyId": nil,
	}
	decryption := map[string]any{"masterPasswordUnlock": unlock}
	if a.KeyID.Valid {
		unlock["containedKeyId"] = a.KeyID.String
		decryption["userKeyId"] = a.KeyID.String
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profile": s.profileJSON(a, orgs), "folders": folderJSON, "collections": collections, "policies": []any{},
		"policiesNew": []any{}, "ciphers": cipherJSON, "domains": dom, "sends": []any{},
		"userDecryption": decryption,
		"object":         "sync",
	})
}

// --- Folders ---

type folder struct {
	ID, Name   string
	RevisionMs int64
}

func (f folder) json() map[string]any {
	return map[string]any{"id": f.ID, "name": f.Name, "revisionDate": date(f.RevisionMs), "object": "folder"}
}

func (s *Service) folders(ctx context.Context, userID string) ([]folder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, revision_ms FROM vault_folders WHERE user_id = ? ORDER BY created_ms`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []folder
	for rows.Next() {
		var f folder
		if err := rows.Scan(&f.ID, &f.Name, &f.RevisionMs); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) folder(ctx context.Context, userID, id string) (folder, error) {
	f := folder{ID: id}
	err := s.db.QueryRowContext(ctx, `SELECT name, revision_ms FROM vault_folders WHERE id = ? AND user_id = ?`, id, userID).Scan(&f.Name, &f.RevisionMs)
	if errors.Is(err, sql.ErrNoRows) {
		return f, errNotFound
	}
	return f, err
}

func encName(name string) (string, error) {
	if strings.TrimSpace(name) == "" || len(name) > 10_000 {
		return "", badRequest("A name is required.")
	}
	return name, nil
}

func (s *Service) handleListFolders(w http.ResponseWriter, r *http.Request, au authed) {
	fs, err := s.folders(r.Context(), au.Account.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out []any
	for _, f := range fs {
		out = append(out, f.json())
	}
	writeJSON(w, http.StatusOK, list(out))
}

func (s *Service) handleGetFolder(w http.ResponseWriter, r *http.Request, au authed) {
	f, err := s.folder(r.Context(), au.Account.UserID, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f.json())
}

func (s *Service) createFolder(ctx context.Context, tx *sql.Tx, userID, name string) (folder, error) {
	name, err := encName(name)
	if err != nil {
		return folder{}, err
	}
	f := folder{ID: newID(), Name: name, RevisionMs: s.now().UnixMilli()}
	_, err = tx.ExecContext(ctx, `INSERT INTO vault_folders (id, user_id, name, created_ms, revision_ms) VALUES (?, ?, ?, ?, ?)`,
		f.ID, userID, f.Name, f.RevisionMs, f.RevisionMs)
	return f, err
}

func (s *Service) handleCreateFolder(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	var f folder
	err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) (err error) {
		f, err = s.createFolder(r.Context(), tx, au.Account.UserID, req.Name)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushFolder(au, syncFolderCreate, f.ID)
	writeJSON(w, http.StatusOK, f.json())
}

func (s *Service) handleUpdateFolder(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	name, err := encName(req.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id := r.PathValue("id")
	err = s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `UPDATE vault_folders SET name = ?, revision_ms = ? WHERE id = ? AND user_id = ?`,
			name, s.now().UnixMilli(), id, au.Account.UserID)
		return mustChange(res, err)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushFolder(au, syncFolderUpdate, id)
	f, err := s.folder(r.Context(), au.Account.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f.json())
}

// handleDeleteFolder deletes a folder; its items stay, outside any folder.
func (s *Service) handleDeleteFolder(w http.ResponseWriter, r *http.Request, au authed) {
	err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
		now := s.now().UnixMilli()
		if _, err := tx.ExecContext(r.Context(), `UPDATE vault_ciphers SET revision_ms = ? WHERE id IN
			(SELECT cipher_id FROM vault_cipher_prefs WHERE folder_id = ? AND user_id = ?)`,
			now, r.PathValue("id"), au.Account.UserID); err != nil {
			return err
		}
		res, err := tx.ExecContext(r.Context(), `DELETE FROM vault_folders WHERE id = ? AND user_id = ?`, r.PathValue("id"), au.Account.UserID)
		return mustChange(res, err)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushFolder(au, syncFolderDelete, r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{})
}

func mustChange(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	return nil
}

// inTx runs fn in a transaction and records the change in the account's
// revision date.
func (s *Service) inTx(ctx context.Context, userID string, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	if err := s.touch(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// lowerFirst turns "Name" into "name": some apps send PascalCase keys.
func lowerFirst(k string) string {
	if k == "" {
		return k
	}
	r := []rune(k)
	r[0] = unicode.ToLower(r[0])
	return string(r)
}
