package vault

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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
	UserID     sql.NullString // a personal item's owner
	OrgID      sql.NullString // or a shared item's organization
	Type       int
	FolderID   sql.NullString // the viewing user's own
	Data       map[string]json.RawMessage
	Favorite   bool          // the viewing user's own
	ArchivedMs sql.NullInt64 // the viewing user's own
	CreatedMs  int64
	RevisionMs int64
	DeletedMs  sql.NullInt64

	// For the viewing user, set by acl.apply.
	Collections   []string // all the item's collections (shared items)
	CollectionIDs []string // those the user sees
	Edit          bool
	ViewPassword  bool

	Attachments []map[string]any // filled by the loaders (attachments.go)
}

// cipherSelect reads items with the folder, favorite and archive date of user ?1.
const cipherSelect = `SELECT c.id, c.user_id, c.org_id, c.type, p.folder_id, c.data, COALESCE(p.favorite, 0),
	p.archived_ms, c.created_ms, c.revision_ms, c.deleted_ms
	FROM vault_ciphers c LEFT JOIN vault_cipher_prefs p ON p.cipher_id = c.id AND p.user_id = ?1`

func scanCipher(row interface{ Scan(...any) error }) (cipher, error) {
	var c cipher
	var data string
	if err := row.Scan(&c.ID, &c.UserID, &c.OrgID, &c.Type, &c.FolderID, &data, &c.Favorite, &c.ArchivedMs, &c.CreatedMs, &c.RevisionMs, &c.DeletedMs); err != nil {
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
	ids := c.CollectionIDs
	if ids == nil {
		ids = []string{}
	}
	out := map[string]any{
		"object": "cipherDetails", "id": c.ID, "type": c.Type, "organizationId": nil, "collectionIds": ids,
		"folderId": nil, "favorite": c.Favorite, "edit": c.Edit, "viewPassword": c.ViewPassword,
		"permissions":  map[string]any{"delete": c.Edit, "restore": c.Edit},
		"creationDate": date(c.CreatedMs), "revisionDate": date(c.RevisionMs), "deletedDate": nil, "archivedDate": nil,
		"attachments": nil, "organizationUseTotp": true, "reprompt": 0,
		"key": get("key"), "name": get("name"), "notes": get("notes"), "fields": get("fields"),
		"passwordHistory": get("passwordHistory"),
	}
	if c.OrgID.Valid {
		out["organizationId"] = c.OrgID.String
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
	if c.ArchivedMs.Valid {
		out["archivedDate"] = date(c.ArchivedMs.Int64)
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

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ciphers lists the items a user sees: their own, and shared ones through
// their organizations.
func (s *Service) ciphers(ctx context.Context, userID string) ([]cipher, error) {
	return s.loadCiphers(ctx, s.db, userID, `WHERE c.user_id = ?1 OR c.org_id IN (SELECT org_id FROM vault_org_members
		WHERE user_id = ?1 AND status = 2) ORDER BY c.created_ms`)
}

func (s *Service) loadCiphers(ctx context.Context, q querier, userID, where string, args ...any) ([]cipher, error) {
	acl, err := s.loadACL(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, cipherSelect+" "+where, append([]any{userID}, args...)...)
	if err != nil {
		return nil, err
	}
	var all []cipher
	for rows.Next() {
		c, err := scanCipher(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var shared []string
	for _, c := range all {
		if c.OrgID.Valid {
			shared = append(shared, c.ID)
		}
	}
	colls, err := cipherCollections(ctx, q, shared)
	if err != nil {
		return nil, err
	}
	var out []cipher
	var ids []string
	for _, c := range all {
		c.Collections = colls[c.ID]
		if acl.apply(&c) {
			out = append(out, c)
			ids = append(ids, c.ID)
		}
	}
	atts, err := s.attachments(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		s.withAttachments(&out[i], atts[out[i].ID])
	}
	return out, nil
}

// cipherCollections maps items to their collections.
func cipherCollections(ctx context.Context, q querier, ids []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	list, _ := json.Marshal(ids)
	rows, err := q.QueryContext(ctx, `SELECT cipher_id, collection_id FROM vault_cipher_collections
		WHERE cipher_id IN (SELECT value FROM json_each(?)) ORDER BY collection_id`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c, coll string
		if err := rows.Scan(&c, &coll); err != nil {
			return nil, err
		}
		out[c] = append(out[c], coll)
	}
	return out, rows.Err()
}

// cipherByID loads an item the user can see.
func (s *Service) cipherByID(ctx context.Context, q querier, userID, id string) (cipher, error) {
	cs, err := s.loadCiphers(ctx, q, userID, `WHERE c.id = ?2`, id)
	if err != nil {
		return cipher{}, err
	}
	if len(cs) == 0 {
		return cipher{}, errNotFound
	}
	return cs[0], nil
}

var errReadOnly = &apiError{status: http.StatusBadRequest, message: "You can't edit this item."}

// cipherFor loads an item the user can see, and may change if edit is set.
func (s *Service) cipherFor(ctx context.Context, q querier, userID, id string, edit bool) (cipher, error) {
	c, err := s.cipherByID(ctx, q, userID, id)
	if err == nil && edit && !c.Edit {
		err = errReadOnly
	}
	return c, err
}

// setPrefs records a user's folder and favorite flag for an item.
func setPrefs(ctx context.Context, tx *sql.Tx, userID, cipherID string, folderID sql.NullString, favorite bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO vault_cipher_prefs (cipher_id, user_id, folder_id, favorite) VALUES (?, ?, ?, ?)
		ON CONFLICT (cipher_id, user_id) DO UPDATE SET folder_id = excluded.folder_id, favorite = excluded.favorite`,
		cipherID, userID, folderID, favorite)
	return err
}

// cipherInput is an item as an app sends it.
type cipherInput struct {
	Type        int
	FolderID    string
	Favorite    bool
	LastKnown   string // lastKnownRevisionDate, for conflict checks
	OrgID       string
	Data        map[string]json.RawMessage
	Collections []string                  // with POST /ciphers/create and shares
	Attachments map[string]attachmentKeys // attachments2: keys re-encrypted (sharing, key rotation)
}

type attachmentKeys struct {
	FileName string `json:"fileName"`
	Key      string `json:"key"`
}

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
	json.Unmarshal(norm["attachments2"], &in.Attachments)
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

// readCipher reads an item, bare or wrapped with its collections
// ({"cipher": {...}, "collectionIds": [...]}, from POST /ciphers/create
// and shares).
func (s *Service) readCipher(r *http.Request) (cipherInput, error) {
	var raw map[string]json.RawMessage
	if err := decode(r, maxBody, &raw); err != nil {
		return cipherInput{}, err
	}
	return wrappedCipher(raw)
}

func wrappedCipher(raw map[string]json.RawMessage) (cipherInput, error) {
	inner, ok := raw["cipher"]
	if !ok {
		inner, ok = raw["Cipher"]
	}
	if !ok {
		return parseCipher(raw)
	}
	var ids []string
	if json.Unmarshal(raw["collectionIds"], &ids) != nil || ids == nil {
		json.Unmarshal(raw["CollectionIds"], &ids)
	}
	var item map[string]json.RawMessage
	if err := json.Unmarshal(inner, &item); err != nil {
		return cipherInput{}, badRequest("Invalid item.")
	}
	in, err := parseCipher(item)
	in.Collections = ids
	return in, err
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

// insertCipher adds an item: the user's own, or the organization's (in
// collections the user may write to).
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
	if in.OrgID == "" {
		_, err = tx.ExecContext(ctx, `INSERT INTO vault_ciphers (id, user_id, type, data, created_ms, revision_ms)
			VALUES (?, ?, ?, ?, ?, ?)`, id, userID, in.Type, data, now, now)
	} else {
		if err := s.checkCollections(ctx, tx, userID, in.OrgID, in.Collections); err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO vault_ciphers (id, org_id, type, data, created_ms, revision_ms)
			VALUES (?, ?, ?, ?, ?, ?)`, id, in.OrgID, in.Type, data, now, now)
		if err == nil {
			err = setCollections(ctx, tx, id, in.Collections)
		}
		if err == nil {
			err = s.touchOrg(ctx, tx, in.OrgID)
		}
	}
	if err == nil && (folderID.Valid || in.Favorite) {
		err = setPrefs(ctx, tx, userID, id, folderID, in.Favorite)
	}
	return id, err
}

func (s *Service) handleCreateCipher(w http.ResponseWriter, r *http.Request, au authed) {
	in, err := s.readCipher(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var id string
	var users []string
	err = s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) (err error) {
		if id, err = s.insertCipher(r.Context(), tx, au.Account.UserID, in); err != nil {
			return err
		}
		users, err = s.cipherUsers(r.Context(), tx, id)
		return err
	})
	if err == nil {
		s.pushItem(au, syncCipherCreate, id, in.OrgID, users)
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
// lost). An item stays where it is: sharing moves it to an organization.
func (s *Service) handleUpdateCipher(w http.ResponseWriter, r *http.Request, au authed) {
	in, err := s.readCipher(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	id, userID := r.PathValue("id"), au.Account.UserID
	var cur cipher
	var users []string
	err = s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		cur, err = s.cipherFor(r.Context(), tx, userID, id, true)
		if err != nil {
			return err
		}
		if in.LastKnown != "" {
			if t, err := time.Parse(time.RFC3339Nano, in.LastKnown); err == nil && cur.RevisionMs-t.UnixMilli() > 1000 {
				return errStale
			}
		}
		if in.OrgID != cur.OrgID.String {
			return badRequest("The item's organization doesn't match. Sync the app and try again.")
		}
		if err := s.writeCipher(r.Context(), tx, userID, cur, in); err != nil {
			return err
		}
		users, err = s.cipherUsers(r.Context(), tx, id)
		return err
	})
	if err == nil {
		s.pushItem(au, syncCipherUpdate, id, cur.OrgID.String, users)
	}
	s.respondCipher(w, r, au, id, err)
}

// writeCipher stores an edited item's fields, the user's folder and
// favorite, and re-encrypted attachment keys.
func (s *Service) writeCipher(ctx context.Context, tx *sql.Tx, userID string, cur cipher, in cipherInput) error {
	folderID, err := s.checkFolder(ctx, tx, userID, in.FolderID)
	if err != nil {
		return err
	}
	data, err := encodeData(in.Data)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE vault_ciphers SET type = ?, data = ?, revision_ms = ? WHERE id = ?`,
		in.Type, data, s.now().UnixMilli(), cur.ID); err != nil {
		return err
	}
	if err := setPrefs(ctx, tx, userID, cur.ID, folderID, in.Favorite); err != nil {
		return err
	}
	for aid, a := range in.Attachments {
		if a.Key == "" || a.FileName == "" || len(a.Key) > 4096 || len(a.FileName) > 4096 {
			return badRequest("Invalid attachment.")
		}
		// Unknown ids are skipped, as an app may hold a stale list.
		if _, err := tx.ExecContext(ctx, `UPDATE vault_attachments SET key = ?, file_name = ? WHERE id = ? AND cipher_id = ?`,
			a.Key, a.FileName, aid, cur.ID); err != nil {
			return err
		}
	}
	if cur.OrgID.Valid {
		return s.touchOrg(ctx, tx, cur.OrgID.String)
	}
	return nil
}

// handlePartial changes only the user's folder and favorite flag.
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
		if _, err := s.cipherFor(r.Context(), tx, userID, id, false); err != nil {
			return err
		}
		fid := ""
		if req.FolderID != nil {
			fid = *req.FolderID
		}
		folderID, err := s.checkFolder(r.Context(), tx, userID, fid)
		if err != nil {
			return err
		}
		return setPrefs(r.Context(), tx, userID, id, folderID, req.Favorite)
	})
	if err == nil {
		s.pushItem(au, syncCipherUpdate, id, "", []string{userID})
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

// change is an item that changed and who sees it, for notifications.
type change struct {
	ID, OrgID string
	Users     []string
}

func (s *Service) apply(ctx context.Context, tx *sql.Tx, userID, id string, op bulkOp) (change, error) {
	c, err := s.cipherFor(ctx, tx, userID, id, true)
	if err != nil {
		return change{}, err
	}
	users, err := s.cipherUsers(ctx, tx, id) // before a delete takes them away
	if err != nil {
		return change{}, err
	}
	now := s.now().UnixMilli()
	switch op {
	case softDelete:
		_, err = tx.ExecContext(ctx, `UPDATE vault_ciphers SET deleted_ms = ?, revision_ms = ? WHERE id = ?`, now, now, id)
	case hardDelete:
		_, err = tx.ExecContext(ctx, `DELETE FROM vault_ciphers WHERE id = ?`, id)
	case restore:
		_, err = tx.ExecContext(ctx, `UPDATE vault_ciphers SET deleted_ms = NULL, revision_ms = ? WHERE id = ?`, now, id)
	}
	if err == nil && c.OrgID.Valid {
		err = s.touchOrg(ctx, tx, c.OrgID.String)
	}
	return change{ID: id, OrgID: c.OrgID.String, Users: users}, err
}

func (s *Service) handleOne(op bulkOp) func(http.ResponseWriter, *http.Request, authed) {
	return func(w http.ResponseWriter, r *http.Request, au authed) {
		id := r.PathValue("id")
		var ch change
		err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) (err error) {
			ch, err = s.apply(r.Context(), tx, au.Account.UserID, id, op)
			return err
		})
		if err == nil {
			s.pushItem(au, op.update(), id, ch.OrgID, ch.Users)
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
		var changes []change
		err := s.inTx(r.Context(), au.Account.UserID, func(tx *sql.Tx) error {
			for _, id := range req.IDs {
				ch, err := s.apply(r.Context(), tx, au.Account.UserID, id, op)
				if err != nil {
					return err
				}
				changes = append(changes, ch)
			}
			return nil
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.pushChanges(au, op.update(), changes)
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

// handleMove puts items in one of the user's folders (or none).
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
	var changes []change
	err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
		folderID, err := s.checkFolder(r.Context(), tx, userID, req.FolderID)
		if err != nil {
			return err
		}
		for _, id := range req.IDs {
			c, err := s.cipherFor(r.Context(), tx, userID, id, false)
			if err != nil {
				return err
			}
			if err := setPrefs(r.Context(), tx, userID, id, folderID, c.Favorite); err != nil {
				return err
			}
			changes = append(changes, change{ID: id, Users: []string{userID}})
		}
		return nil
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushChanges(au, syncCipherUpdate, changes)
	writeJSON(w, http.StatusOK, map[string]any{})
}

// handleArchive archives items (archive) or brings them back. Like folder
// and favorite, the archive is each user's own: an archived shared item
// stays in the other members' vaults. The apps call it for one item
// (PUT /ciphers/{id}/archive) or several ({"ids": [...]}), and read the
// items back.
func (s *Service) handleArchive(archive bool) func(http.ResponseWriter, *http.Request, authed) {
	return func(w http.ResponseWriter, r *http.Request, au authed) {
		ids := []string{r.PathValue("id")}
		if ids[0] == "" {
			var req struct {
				IDs []string `json:"ids"`
			}
			if err := decode(r, maxBody, &req); err != nil {
				s.fail(w, r, err)
				return
			}
			ids = req.IDs
		}
		userID := au.Account.UserID
		var at sql.NullInt64
		if archive {
			at = sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
		}
		var changes []change
		err := s.inTx(r.Context(), userID, func(tx *sql.Tx) error {
			for _, id := range ids {
				c, err := s.cipherFor(r.Context(), tx, userID, id, false)
				if err != nil {
					return err
				}
				if archive && c.DeletedMs.Valid {
					return errArchiveDeleted
				}
				if _, err := tx.ExecContext(r.Context(), `INSERT INTO vault_cipher_prefs (cipher_id, user_id, folder_id, favorite, archived_ms)
					VALUES (?, ?, ?, ?, ?)
					ON CONFLICT (cipher_id, user_id) DO UPDATE SET archived_ms = excluded.archived_ms`,
					id, userID, c.FolderID, c.Favorite, at); err != nil {
					return err
				}
				changes = append(changes, change{ID: id, Users: []string{userID}})
			}
			return nil
		})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.pushChanges(au, syncCipherUpdate, changes)
		var out []any
		for _, id := range ids {
			c, err := s.cipherByID(r.Context(), s.db, userID, id)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			out = append(out, c.json())
		}
		if r.PathValue("id") != "" {
			writeJSON(w, http.StatusOK, out[0])
			return
		}
		writeJSON(w, http.StatusOK, list(out))
	}
}

var errArchiveDeleted = &apiError{status: http.StatusBadRequest, message: "Restore the item from the trash before archiving it."}

// pushChanges tells the apps about a change to several items: one message
// each while they are few, else a full sync.
func (s *Service) pushChanges(au authed, t updateType, changes []change) {
	if len(changes) > 20 {
		seen := map[string]bool{}
		for _, ch := range changes {
			for _, u := range ch.Users {
				if !seen[u] {
					seen[u] = true
					s.pushUser(u, au.Device.Identifier, syncCiphers)
				}
			}
		}
		return
	}
	for _, ch := range changes {
		s.pushItem(au, t, ch.ID, ch.OrgID, ch.Users)
	}
}

// handleImport adds many items and folders at once (an app's import from
// another password manager or an export).
func (s *Service) handleImport(w http.ResponseWriter, r *http.Request, au authed) {
	var req Import
	if err := decode(r, maxImportBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	userID := au.Account.UserID
	if err := s.importItems(r.Context(), userID, req); err != nil {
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
	if r.URL.Query().Get("organizationId") != "" {
		s.fail(w, r, badRequest("Emptying a shared vault isn't supported."))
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
