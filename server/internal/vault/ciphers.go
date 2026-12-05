package vault

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// An item ("cipher") is stored as the app sent it: a JSON object of
// encrypted fields the server can't read. The server keeps the fields it
// needs apart (type, folder, favorite, dates) and only checks shapes.

// typeKeys names each item type's field object.
var typeKeys = map[int]string{
	1: "login", 2: "secureNote", 3: "card", 4: "identity", 5: "sshKey",
	6: "bankAccount", 7: "driversLicense", 8: "passport",
}

// storedKeys are the item fields kept besides the type's own object.
var storedKeys = map[string]bool{
	"name": true, "notes": true, "fields": true, "passwordHistory": true, "key": true, "reprompt": true, "data": true,
}

type cipher struct {
	ID         string
	Type       int
	FolderID   sql.NullString
	Data       map[string]json.RawMessage
	Favorite   bool
	CreatedMs  int64
	RevisionMs int64
	DeletedMs  sql.NullInt64

	Attachments []map[string]any // filled by the loaders (attachments.go)
}

const cipherColumns = `id, type, folder_id, data, favorite, created_ms, revision_ms, deleted_ms`

func scanCipher(row interface{ Scan(...any) error }) (cipher, error) {
	var c cipher
	var data string
	if err := row.Scan(&c.ID, &c.Type, &c.FolderID, &data, &c.Favorite, &c.CreatedMs, &c.RevisionMs, &c.DeletedMs); err != nil {
		return c, err
	}
	if err := json.Unmarshal([]byte(data), &c.Data); err != nil {
		c.Data = map[string]json.RawMessage{}
	}
	return c, nil
}

var null = json.RawMessage("null")

func (c cipher) json() map[string]any {
	get := func(k string) json.RawMessage {
		if v, ok := c.Data[k]; ok {
			return v
		}
		return null
	}
	out := map[string]any{
		"object": "cipherDetails", "id": c.ID, "type": c.Type, "organizationId": nil, "collectionIds": []any{},
		"folderId": nil, "favorite": c.Favorite, "edit": true, "viewPassword": true,
		"permissions":  map[string]any{"delete": true, "restore": true},
		"creationDate": date(c.CreatedMs), "revisionDate": date(c.RevisionMs), "deletedDate": nil, "archivedDate": nil,
		"attachments": nil, "organizationUseTotp": true, "reprompt": 0,
		"key": get("key"), "name": get("name"), "notes": get("notes"), "fields": get("fields"),
		"passwordHistory": get("passwordHistory"),
	}
	if r, ok := c.Data["reprompt"]; ok && (bytes.Equal(r, []byte("0")) || bytes.Equal(r, []byte("1"))) {
		out["reprompt"] = r
	}
	if c.FolderID.Valid {
		out["folderId"] = c.FolderID.String
	}
	if len(c.Attachments) > 0 {
		out["attachments"] = c.Attachments
	}
	if c.DeletedMs.Valid {
		out["deletedDate"] = date(c.DeletedMs.Int64)
	}
	for _, k := range typeKeys {
		out[k] = nil
	}
	if blob, ok := c.Data["data"]; ok && !bytes.Equal(blob, null) {
		out["data"] = blob // the newer single encrypted blob
	}
	if k := typeKeys[c.Type]; k != "" {
		v := get(k)
		if c.Type == 2 && bytes.Equal(v, null) {
			v = json.RawMessage(`{"type":0}`)
		}
		if c.Type == 1 {
			v = withLegacyURI(v)
		}
		out[k] = v
	}
	return out
}

// withLegacyURI fills login.uri from the first of login.uris, for apps that
// still read the old single field.
func withLegacyURI(login json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(login, &m) != nil || m == nil {
		return login
	}
	var uris []map[string]json.RawMessage
	json.Unmarshal(m["uris"], &uris)
	if len(uris) > 0 {
		m["uri"] = uris[0]["uri"]
	} else {
		m["uri"] = null
	}
	b, _ := json.Marshal(m)
	return b
}

func (s *Service) ciphers(ctx context.Context, userID string) ([]cipher, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cipherColumns+` FROM vault_ciphers WHERE user_id = ? ORDER BY created_ms`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cipher
	for rows.Next() {
		c, err := scanCipher(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	atts, err := s.attachments(ctx, s.db, userID, "")
	if err != nil {
		return nil, err
	}
	for i := range out {
		s.withAttachments(&out[i], atts[out[i].ID])
	}
	return out, nil
}

func (s *Service) cipherByID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, userID, id string) (cipher, error) {
	c, err := scanCipher(q.QueryRowContext(ctx, `SELECT `+cipherColumns+` FROM vault_ciphers WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil {
		return c, err
	}
	atts, err := s.attachments(ctx, q, userID, id)
	if err != nil {
		return c, err
	}
	s.withAttachments(&c, atts[id])
	return c, nil
}

// cipherInput is an item as an app sends it.
type cipherInput struct {
	Type       int
	FolderID   string
	Favorite   bool
	LastKnown  string // lastKnownRevisionDate, for conflict checks
	OrgID      string
	Data       map[string]json.RawMessage
	Collection []string
}

var errOrganizations = badRequest("Sharing items with organizations isn't supported on this server yet.")

// parseCipher picks the stored fields out of an item.
func parseCipher(raw map[string]json.RawMessage) (cipherInput, error) {
	in := cipherInput{Data: map[string]json.RawMessage{}}
	norm := map[string]json.RawMessage{}
	for k, v := range raw {
		norm[lowerFirst(k)] = v
	}
	if err := json.Unmarshal(norm["type"], &in.Type); err != nil || typeKeys[in.Type] == "" {
		return in, badRequest("Unknown item type.")
	}
	json.Unmarshal(norm["folderId"], &in.FolderID)
	json.Unmarshal(norm["favorite"], &in.Favorite)
	json.Unmarshal(norm["lastKnownRevisionDate"], &in.LastKnown)
	json.Unmarshal(norm["organizationId"], &in.OrgID)
	if in.OrgID != "" {
		return in, errOrganizations
	}
	for k, v := range norm {
		if storedKeys[k] || k == typeKeys[in.Type] {
			in.Data[k] = v
		}
	}
	var name string
	if json.Unmarshal(in.Data["name"], &name) != nil || name == "" {
		if _, blob := in.Data["data"]; !blob {
			return in, badRequest("An item needs a name.")
		}
	}
	return in, nil
}

func (s *Service) readCipher(r *http.Request) (cipherInput, error) {
	var raw map[string]json.RawMessage
	if err := decode(r, maxBody, &raw); err != nil {
		return cipherInput{}, err
	}
	// POST /ciphers/create wraps the item: {"cipher": {...}, "collectionIds": [...]}.
	if inner, ok := raw["cipher"]; ok {
		var ids []string
		json.Unmarshal(raw["collectionIds"], &ids)
		if len(ids) > 0 {
			return cipherInput{}, errOrganizations
		}
		raw = nil
		if err := json.Unmarshal(inner, &raw); err != nil {
			return cipherInput{}, badRequest("Invalid item.")
		}
	}
	return parseCipher(raw)
}

func (s *Service) checkFolder(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID, folderID string) (sql.NullString, error) {
	if folderID == "" {
		return sql.NullString{}, nil
	}
	var ok bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM vault_folders WHERE id = ? AND user_id = ?)`, folderID, userID).Scan(&ok); err != nil {
		return sql.NullString{}, err
	}
	if !ok {
		return sql.NullString{}, badRequest("That folder doesn't exist.")
	}
	return sql.NullString{String: folderID, Valid: true}, nil
}

func encodeData(d map[string]json.RawMessage) (string, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return "", badRequest("Invalid item.")
	}
	if len(b) > maxCipherData {
		return "", errTooLarge
	}
	return string(b), nil
}

func (s *Service) insertCipher(ctx context.Context, tx *sql.Tx, userID string, in cipherInput) (string, error) {
	folderID, err := s.checkFolder(ctx, tx, userID, in.FolderID)
	if err != nil {
		return "", err
	}
	data, err := encodeData(in.Data)
	if err != nil {
		return "", err
	}
	id, now := newID(), s.now().UnixMilli()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO vault_ciphers (id, user_id, folder_id, type, data, favorite, created_ms, revision_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, userID, folderID, in.Type, data, in.Favorite, now, now)
	return id, err
}

func (s *Service) handleCreateCipher(w http.ResponseWriter, r *http.Request, au authed) {
	in, err := s.readCipher(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var id string
	err = s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) (err error) {
		id, err = s.insertCipher(r.Context(), tx, au.Account.UserID, in)
		return err
	})
	if err == nil {
		s.pushCipher(au, syncCipherCreate, id)
	}
	s.respondCipher(w, r, au, id, err)
}

func (s *Service) respondCipher(w http.ResponseWriter, r *http.Request, au authed, id string, err error) {
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.cipherByID(r.Context(), s.db, au.Account.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c.json())
}

func (s *Service) handleGetCipher(w http.ResponseWriter, r *http.Request, au authed) {
	s.respondCipher(w, r, au, r.PathValue("id"), nil)
}

func (s *Service) handleListCiphers(w http.ResponseWriter, r *http.Request, au authed) {
	cs, err := s.ciphers(r.Context(), au.Account.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var out []any
	for _, c := range cs {
		out = append(out, c.json())
	}
	writeJSON(w, http.StatusOK, list(out))
}

var errStale = badRequest("The client copy of this item is out of date. Sync the app and try again.")

// handleUpdateCipher replaces an item, unless the app edited an older
// version than the server has (then it must sync first, so no change is
// lost).
func (s *Service) handleUpdateCipher(w http.ResponseWriter, r *http.Request, au authed) {
	in, err := s.readCipher(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id, userID := r.PathValue("id"), au.Account.UserID
	err = s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		cur, err := s.cipherByID(r.Context(), tx, userID, id)
		if err != nil {
			return err
		}
		if in.LastKnown != "" {
			if t, err := time.Parse(time.RFC3339Nano, in.LastKnown); err == nil && cur.RevisionMs-t.UnixMilli() > 1000 {
				return errStale
			}
		}
		folderID, err := s.checkFolder(r.Context(), tx, userID, in.FolderID)
		if err != nil {
			return err
		}
		data, err := encodeData(in.Data)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `UPDATE vault_ciphers SET type = ?, folder_id = ?, data = ?, favorite = ?, revision_ms = ?
			WHERE id = ? AND user_id = ?`, in.Type, folderID, data, in.Favorite, s.now().UnixMilli(), id, userID)
		return err
	})
	if err == nil {
		s.pushCipher(au, syncCipherUpdate, id)
	}
	s.respondCipher(w, r, au, id, err)
}

// handlePartial changes only the folder and favorite flag.
func (s *Service) handlePartial(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		FolderID *string `json:"folderId"`
		Favorite bool    `json:"favorite"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	id, userID := r.PathValue("id"), au.Account.UserID
	err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		fid := ""
		if req.FolderID != nil {
			fid = *req.FolderID
		}
		folderID, err := s.checkFolder(r.Context(), tx, userID, fid)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(r.Context(), `UPDATE vault_ciphers SET folder_id = ?, favorite = ?, revision_ms = ? WHERE id = ? AND user_id = ?`,
			folderID, req.Favorite, s.now().UnixMilli(), id, userID)
		return mustChange(res, err)
	})
	if err == nil {
		s.pushCipher(au, syncCipherUpdate, id)
	}
	s.respondCipher(w, r, au, id, err)
}

type bulkOp int

const (
	softDelete bulkOp = iota // to the vault's trash
	hardDelete               // for good
	restore                  // out of the trash
)

// update is how the other apps hear of op.
func (op bulkOp) update() updateType {
	if op == hardDelete {
		return syncLoginDelete
	}
	return syncCipherUpdate
}

func (s *Service) apply(ctx context.Context, tx *sql.Tx, userID, id string, op bulkOp) error {
	now := s.now().UnixMilli()
	var res sql.Result
	var err error
	switch op {
	case softDelete:
		res, err = tx.ExecContext(ctx, `UPDATE vault_ciphers SET deleted_ms = ?, revision_ms = ? WHERE id = ? AND user_id = ?`, now, now, id, userID)
	case hardDelete:
		res, err = tx.ExecContext(ctx, `DELETE FROM vault_ciphers WHERE id = ? AND user_id = ?`, id, userID)
	case restore:
		res, err = tx.ExecContext(ctx, `UPDATE vault_ciphers SET deleted_ms = NULL, revision_ms = ? WHERE id = ? AND user_id = ?`, now, id, userID)
	}
	return mustChange(res, err)
}

func (s *Service) handleOne(op bulkOp) func(http.ResponseWriter, *http.Request, authed) {
	return func(w http.ResponseWriter, r *http.Request, au authed) {
		id := r.PathValue("id")
		err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
			return s.apply(r.Context(), tx, au.Account.UserID, id, op)
		})
		if err == nil {
			s.pushCipher(au, op.update(), id)
		}
		if op == restore {
			s.respondCipher(w, r, au, id, err)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if op == hardDelete {
			s.removeCipherFiles(id)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

func (s *Service) handleBulk(op bulkOp) func(http.ResponseWriter, *http.Request, authed) {
	return func(w http.ResponseWriter, r *http.Request, au authed) {
		var req struct {
			IDs []string `json:"ids"`
		}
		if err := decode(r, maxBody, &req); err != nil {
			s.fail(w, r, err)
			return
		}
		err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
			for _, id := range req.IDs {
				if err := s.apply(r.Context(), tx, au.Account.UserID, id, op); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.pushCiphers(au, op.update(), req.IDs)
		if op == hardDelete {
			s.removeCipherFiles(req.IDs...)
		}
		if op != restore {
			writeJSON(w, http.StatusOK, map[string]any{})
			return
		}
		var out []any
		for _, id := range req.IDs {
			if c, err := s.cipherByID(r.Context(), s.db, au.Account.UserID, id); err == nil {
				out = append(out, c.json())
			}
		}
		writeJSON(w, http.StatusOK, list(out))
	}
}

func (s *Service) handleMove(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		IDs      []string `json:"ids"`
		FolderID string   `json:"folderId"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	userID := au.Account.UserID
	err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		folderID, err := s.checkFolder(r.Context(), tx, userID, req.FolderID)
		if err != nil {
			return err
		}
		for _, id := range req.IDs {
			res, err := tx.ExecContext(r.Context(), `UPDATE vault_ciphers SET folder_id = ?, revision_ms = ? WHERE id = ? AND user_id = ?`,
				folderID, s.now().UnixMilli(), id, userID)
			if err := mustChange(res, err); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushCiphers(au, syncCipherUpdate, req.IDs)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// pushCiphers tells the other apps about a change to several items: one
// message each while they are few, else a full sync.
func (s *Service) pushCiphers(au authed, t updateType, ids []string) {
	if len(ids) > 20 {
		s.pushUser(au.Account.UserID, au.Device.Identifier, syncCiphers)
		return
	}
	for _, id := range ids {
		s.pushCipher(au, t, id)
	}
}

// handleImport adds many items and folders at once (an app's import from
// another password manager or an export).
func (s *Service) handleImport(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Ciphers []map[string]json.RawMessage `json:"ciphers"`
		Folders []struct {
			Name string `json:"name"`
		} `json:"folders"`
		Relationships []struct {
			Key   int `json:"key"`   // index into ciphers
			Value int `json:"value"` // index into folders
		} `json:"folderRelationships"`
	}
	if err := decode(r, maxImportBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(req.Ciphers) > 10_000 || len(req.Folders) > 1_000 {
		s.fail(w, r, badRequest("Import at most 10,000 items and 1,000 folders at once."))
		return
	}
	userID := au.Account.UserID
	err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		folderIDs := make([]string, len(req.Folders))
		for i, f := range req.Folders {
			nf, err := s.createFolder(r.Context(), tx, userID, f.Name)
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
			in.FolderID = folderOf[i]
			if _, err := s.insertCipher(r.Context(), tx, userID, in); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushUser(userID, au.Device.Identifier, syncVault)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handlePurge empties the vault (items and folders), after the master
// password.
func (s *Service) handlePurge(w http.ResponseWriter, r *http.Request, au authed) {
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
	var ids []string
	err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(r.Context(), `DELETE FROM vault_ciphers WHERE user_id = ? RETURNING id`, au.Account.UserID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			rows.Scan(&id)
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `DELETE FROM vault_folders WHERE user_id = ?`, au.Account.UserID)
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.removeCipherFiles(ids...)
	s.pushUser(au.Account.UserID, au.Device.Identifier, syncVault)
	s.log.Info("vault: purged", "user", au.Account.UserID)
	writeJSON(w, http.StatusOK, map[string]any{})
}
