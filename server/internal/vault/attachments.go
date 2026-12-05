package vault

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Attachments: the apps encrypt a file with its own key (itself encrypted
// with the item's or the user's key) and upload the ciphertext; the server
// stores it as is. Current apps first create the record
// (POST /ciphers/{id}/attachment/v2), then upload to the URL it returns;
// older ones upload in one go (POST /ciphers/{id}/attachment). Downloads
// go through short-lived signed links, because the apps fetch the file
// without their access token.

const (
	maxAttachment  = 500 << 20 // bytes, like the Bitwarden apps' own limit
	sizeLeeway     = 1 << 20   // the size announced before upload may differ a little
	downloadTTL    = 5 * time.Minute
	staleUploadTTL = 24 * time.Hour // records whose file never came are removed after this
	cleanupEvery   = 24 * time.Hour
)

type attachment struct {
	ID       string
	CipherID string
	FileName string
	Key      sql.NullString
	Size     int64
	Uploaded bool
}

var (
	errNoSpace = badRequest("There isn't enough storage space for this attachment. " +
		"Delete some files or attachments, or ask your KumoKeep administrator for more space.")
	errAttachmentTooLarge = &apiError{status: http.StatusRequestEntityTooLarge, message: "Attachments can be at most 500 MB."}
)

func newAttachmentID() string {
	b := make([]byte, 10)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// safeID checks an id before it becomes part of a path: UUIDs and our
// attachment ids only.
func safeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && c != '-' {
			return false
		}
	}
	return true
}

func (s *Service) attachmentPath(cipherID, id string) string {
	return filepath.Join(s.attachDir, cipherID, id)
}

// attachments returns the uploaded attachments of the given items.
func (s *Service) attachments(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, cipherIDs []string) (map[string][]attachment, error) {
	out := map[string][]attachment{}
	if len(cipherIDs) == 0 {
		return out, nil
	}
	ids, _ := json.Marshal(cipherIDs)
	rows, err := q.QueryContext(ctx, `SELECT id, cipher_id, file_name, key, size FROM vault_attachments
		WHERE uploaded = 1 AND cipher_id IN (SELECT value FROM json_each(?)) ORDER BY created_ms`, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a attachment
		if err := rows.Scan(&a.ID, &a.CipherID, &a.FileName, &a.Key, &a.Size); err != nil {
			return nil, err
		}
		a.Uploaded = true
		out[a.CipherID] = append(out[a.CipherID], a)
	}
	return out, rows.Err()
}

// attachmentByID loads an attachment of an item the caller has checked
// access to.
func (s *Service) attachmentByID(ctx context.Context, cipherID, id string) (attachment, error) {
	a := attachment{ID: id, CipherID: cipherID}
	err := s.db.QueryRowContext(ctx, `SELECT file_name, key, size, uploaded FROM vault_attachments
		WHERE id = ? AND cipher_id = ?`, id, cipherID).Scan(&a.FileName, &a.Key, &a.Size, &a.Uploaded)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errNotFound
	}
	return a, err
}

// attachmentJSON is an attachment as the apps read it. In item listings
// the URL is the plain file address; the download route gives a signed one.
func (s *Service) attachmentJSON(a attachment, signed bool) map[string]any {
	u := s.baseURL.String() + Prefix + "/attachments/" + a.CipherID + "/" + a.ID
	if signed {
		u += "?token=" + s.downloadToken(a.CipherID, a.ID, s.now().Add(downloadTTL))
	}
	var key any
	if a.Key.Valid {
		key = a.Key.String
	}
	return map[string]any{
		"id": a.ID, "url": u, "fileName": a.FileName, "key": key,
		"size": strconv.FormatInt(a.Size, 10), "sizeName": sizeName(a.Size), "object": "attachment",
	}
}

func (s *Service) withAttachments(c *cipher, atts []attachment) {
	c.Attachments = nil
	for _, a := range atts {
		c.Attachments = append(c.Attachments, s.attachmentJSON(a, false))
	}
}

// sizeName is the size the apps show next to an attachment.
func sizeName(n int64) string {
	units := []string{"Bytes", "KB", "MB", "GB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d %s", n, units[0])
	}
	return strconv.FormatFloat(f, 'f', 2, 64) + " " + units[i]
}

func (s *Service) downloadToken(cipherID, id string, exp time.Time) string {
	e := strconv.FormatInt(exp.Unix(), 10)
	m := hmac.New(sha256.New, s.jwtKey)
	m.Write([]byte("attachment\x00" + cipherID + "\x00" + id + "\x00" + e))
	return e + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Service) checkDownloadToken(cipherID, id, token string) bool {
	e, _, ok := strings.Cut(token, ".")
	exp, err := strconv.ParseInt(e, 10, 64)
	if !ok || err != nil || s.now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(token), []byte(s.downloadToken(cipherID, id, time.Unix(exp, 0))))
}

// checkSpace refuses delta more bytes past the user's storage quota, which
// files and attachments share.
func (s *Service) checkSpace(ctx context.Context, userID string, delta int64) error {
	if delta <= 0 {
		return nil
	}
	var quota sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT quota_bytes FROM users WHERE id = ?`, userID).Scan(&quota); err != nil || !quota.Valid {
		return err
	}
	var used int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT SUM(size) FROM nodes WHERE user_id = ?1), 0)
		+ COALESCE((SELECT SUM(size) FROM vault_attachments WHERE user_id = ?1), 0)`, userID).Scan(&used); err != nil {
		return err
	}
	if used+delta > quota.Int64 {
		return errNoSpace
	}
	return nil
}

// bumpCipher marks an item changed (its attachments did), so apps sync
// it, after checking the user may edit it. It returns the item.
func (s *Service) bumpCipher(ctx context.Context, tx *sql.Tx, userID, cipherID string) (cipher, error) {
	c, err := s.cipherFor(ctx, tx, userID, cipherID, true)
	if err != nil {
		return c, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE vault_ciphers SET revision_ms = ? WHERE id = ?`, s.now().UnixMilli(), cipherID); err != nil {
		return c, err
	}
	if c.OrgID.Valid {
		err = s.touchOrg(ctx, tx, c.OrgID.String)
	}
	return c, err
}

// pushAttachment tells everyone who sees the item that its attachments changed.
func (s *Service) pushAttachment(ctx context.Context, au authed, c cipher) {
	users, err := s.cipherUsers(ctx, s.db, c.ID)
	if err != nil {
		return
	}
	s.pushItem(au, syncCipherUpdate, c.ID, c.OrgID.String, users)
}

// handleCreateAttachment records an attachment before its upload (v2).
func (s *Service) handleCreateAttachment(w http.ResponseWriter, r *http.Request, au authed) {
	var req struct {
		Key      string          `json:"key"`
		FileName string          `json:"fileName"`
		FileSize json.RawMessage `json:"fileSize"`
	}
	if err := decode(r, maxBody, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	size, err := strconv.ParseInt(strings.Trim(string(req.FileSize), `"`), 10, 64)
	if err != nil || size < 0 || req.Key == "" || req.FileName == "" || len(req.FileName) > 4096 || len(req.Key) > 4096 {
		s.fail(w, r, badRequest("Invalid attachment."))
		return
	}
	if size > maxAttachment {
		s.fail(w, r, errAttachmentTooLarge)
		return
	}
	userID, cipherID := au.Account.UserID, r.PathValue("id")
	ctx := r.Context()
	if err := s.checkSpace(ctx, userID, size); err != nil {
		s.fail(w, r, err)
		return
	}
	id := newAttachmentID()
	err = s.inTx(ctx, userID, func(tx *sql.Tx) error {
		if _, err := s.bumpCipher(ctx, tx, userID, cipherID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO vault_attachments (id, cipher_id, user_id, file_name, key, size, created_ms)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, cipherID, userID, req.FileName, req.Key, size, s.now().UnixMilli())
		return err
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.cipherByID(ctx, s.db, userID, cipherID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The apps show the item from this response: list the new attachment,
	// though its file is still to come (sync lists it once uploaded).
	c.Attachments = append(c.Attachments, s.attachmentJSON(attachment{
		ID: id, CipherID: cipherID, FileName: req.FileName, Key: sql.NullString{String: req.Key, Valid: true}, Size: size,
	}, false))
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "attachment-fileUpload", "attachmentId": id, "fileUploadType": 0, // 0: upload directly to us
		"url":            "/ciphers/" + cipherID + "/attachment/" + id,
		"cipherResponse": c.json(), "cipherMiniResponse": nil,
	})
}

type upload struct {
	tmp      string // temporary file in the attachments folder
	size     int64
	key      string // legacy uploads send the key with the file
	fileName string // and the (encrypted) name as the part's file name
}

// readUpload streams the multipart "data" part to a temporary file.
func (s *Service) readUpload(r *http.Request) (*upload, error) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, badRequest("The upload must be multipart/form-data.")
	}
	u := &upload{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			u.discard()
			return nil, badRequest("The upload was cut off. Try again.")
		}
		switch part.FormName() {
		case "key":
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			u.key = string(b)
		case "data":
			if u.tmp != "" {
				u.discard()
				return nil, badRequest("Only one file per upload.")
			}
			u.fileName = part.FileName()
			f, err := os.CreateTemp(s.attachDir, ".upload-*")
			if err != nil {
				return nil, err
			}
			u.tmp = f.Name()
			n, err := io.Copy(f, io.LimitReader(part, maxAttachment+1))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				u.discard()
				return nil, badRequest("The upload was cut off. Try again.")
			}
			if n > maxAttachment {
				u.discard()
				return nil, errAttachmentTooLarge
			}
			u.size = n
		}
		part.Close()
	}
	if u.tmp == "" {
		return nil, badRequest("The upload has no file.")
	}
	return u, nil
}

func (u *upload) discard() {
	if u.tmp != "" {
		os.Remove(u.tmp)
	}
}

// store moves the upload into place; the caller removes it again if
// recording it fails.
func (s *Service) store(u *upload, cipherID, id string) (string, error) {
	dir := filepath.Join(s.attachDir, cipherID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := s.attachmentPath(cipherID, id)
	return dst, os.Rename(u.tmp, dst)
}

// handleUploadAttachment receives the file for a record made by
// handleCreateAttachment.
func (s *Service) handleUploadAttachment(w http.ResponseWriter, r *http.Request, au authed) {
	userID, cipherID, id := au.Account.UserID, r.PathValue("id"), r.PathValue("aid")
	ctx := r.Context()
	_, err := s.cipherFor(ctx, s.db, userID, cipherID, true)
	var a attachment
	if err == nil {
		a, err = s.attachmentByID(ctx, cipherID, id)
	}
	if err == nil && a.Uploaded {
		err = badRequest("This attachment was already uploaded.")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.readUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer u.discard()
	if u.size < a.Size-sizeLeeway || u.size > a.Size+sizeLeeway {
		s.fail(w, r, badRequest("The uploaded file isn't the size the app announced. Try again."))
		return
	}
	if err := s.checkSpace(ctx, userID, u.size-a.Size); err != nil {
		s.fail(w, r, err)
		return
	}
	var c cipher
	dst, err := s.store(u, cipherID, id)
	if err == nil {
		err = s.inTx(ctx, userID, func(tx *sql.Tx) (err error) {
			if c, err = s.bumpCipher(ctx, tx, userID, cipherID); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE vault_attachments SET uploaded = 1, size = ? WHERE id = ? AND uploaded = 0`, u.size, id)
			return mustChange(res, err)
		})
		if err != nil {
			os.Remove(dst)
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.pushAttachment(ctx, au, c)
	w.WriteHeader(http.StatusOK)
}

// handleLegacyAttachment creates and uploads an attachment in one request
// (older apps).
func (s *Service) handleLegacyAttachment(w http.ResponseWriter, r *http.Request, au authed) {
	userID, cipherID := au.Account.UserID, r.PathValue("id")
	ctx := r.Context()
	if _, err := s.cipherFor(ctx, s.db, userID, cipherID, true); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.readUpload(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer u.discard()
	if u.key == "" || u.fileName == "" || len(u.fileName) > 4096 {
		s.fail(w, r, badRequest("The upload is missing the attachment's key or name."))
		return
	}
	if err := s.checkSpace(ctx, userID, u.size); err != nil {
		s.fail(w, r, err)
		return
	}
	id := newAttachmentID()
	var c cipher
	dst, err := s.store(u, cipherID, id)
	if err == nil {
		err = s.inTx(ctx, userID, func(tx *sql.Tx) (err error) {
			if c, err = s.bumpCipher(ctx, tx, userID, cipherID); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO vault_attachments (id, cipher_id, user_id, file_name, key, size, uploaded, created_ms)
				VALUES (?, ?, ?, ?, ?, ?, 1, ?)`, id, cipherID, userID, u.fileName, u.key, u.size, s.now().UnixMilli())
			return err
		})
		if err != nil {
			os.Remove(dst)
		}
	}
	if err == nil {
		s.pushAttachment(ctx, au, c)
	}
	s.respondCipher(w, r, au, cipherID, err)
}

// handleGetAttachment gives an app a signed download link.
func (s *Service) handleGetAttachment(w http.ResponseWriter, r *http.Request, au authed) {
	_, err := s.cipherByID(r.Context(), s.db, au.Account.UserID, r.PathValue("id"))
	var a attachment
	if err == nil {
		a, err = s.attachmentByID(r.Context(), r.PathValue("id"), r.PathValue("aid"))
	}
	if err == nil && !a.Uploaded {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.attachmentJSON(a, true))
}

func (s *Service) handleDeleteAttachment(w http.ResponseWriter, r *http.Request, au authed) {
	userID, cipherID, id := au.Account.UserID, r.PathValue("id"), r.PathValue("aid")
	ctx := r.Context()
	var c cipher
	err := s.inTx(ctx, userID, func(tx *sql.Tx) (err error) {
		if c, err = s.bumpCipher(ctx, tx, userID, cipherID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM vault_attachments WHERE id = ? AND cipher_id = ?`, id, cipherID)
		return mustChange(res, err)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if safeID(cipherID) && safeID(id) {
		os.Remove(s.attachmentPath(cipherID, id))
	}
	s.pushAttachment(ctx, au, c)
	c, err = s.cipherByID(ctx, s.db, userID, cipherID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cipher": c.json()})
}

// handleDownload serves an attachment's encrypted file to a signed link.
func (s *Service) handleDownload(w http.ResponseWriter, r *http.Request) {
	cipherID, id := r.PathValue("cid"), r.PathValue("aid")
	if !safeID(cipherID) || !safeID(id) || !s.checkDownloadToken(cipherID, id, r.URL.Query().Get("token")) {
		s.fail(w, r, errNotFound)
		return
	}
	var ok bool
	err := s.db.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM vault_attachments WHERE id = ? AND cipher_id = ? AND uploaded = 1)`,
		id, cipherID).Scan(&ok)
	if err != nil || !ok {
		s.fail(w, r, errNotFound)
		return
	}
	f, err := os.Open(s.attachmentPath(cipherID, id))
	if err != nil {
		s.log.Error("vault: attachment file missing", "cipher", cipherID, "attachment", id, "err", err)
		s.fail(w, r, errNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// removeCipherFiles deletes the attachment files of items deleted for good.
func (s *Service) removeCipherFiles(ids ...string) {
	for _, id := range ids {
		if safeID(id) {
			if err := os.RemoveAll(filepath.Join(s.attachDir, id)); err != nil {
				s.log.Warn("vault: removing attachments", "cipher", id, "err", err)
			}
		}
	}
}

// RunCleanup removes, now and then daily, what deletions elsewhere leave
// behind: records whose file never came, and files without a record (for
// example after a user is deleted).
func (s *Service) RunCleanup(ctx context.Context) {
	t := time.NewTicker(cleanupEvery)
	defer t.Stop()
	for {
		if err := s.Cleanup(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("vault: attachment clean-up", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Cleanup is one pass of RunCleanup.
func (s *Service) Cleanup(ctx context.Context) error {
	cutoff := s.now().Add(-staleUploadTTL)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM vault_attachments WHERE uploaded = 0 AND created_ms < ?`, cutoff.UnixMilli()); err != nil {
		return err
	}
	known := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT cipher_id || '/' || id FROM vault_attachments WHERE uploaded = 1`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		known[k] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(s.attachDir)
	if err != nil {
		return err
	}
	removed := 0
	for _, e := range entries {
		p := filepath.Join(s.attachDir, e.Name())
		if !e.IsDir() {
			// Leftover temporary uploads (from a crash); new ones may be in use.
			if info, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), ".upload-") && info.ModTime().Before(cutoff) {
				os.Remove(p)
			}
			continue
		}
		files, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		left := len(files)
		for _, f := range files {
			if known[e.Name()+"/"+f.Name()] {
				continue
			}
			// An upload is renamed into place just before its record is
			// marked: leave very new files alone.
			if info, err := f.Info(); err != nil || info.ModTime().After(s.now().Add(-time.Hour)) {
				continue
			}
			if err := os.RemoveAll(filepath.Join(p, f.Name())); err == nil {
				removed++
				left--
			}
		}
		if left == 0 {
			os.Remove(p)
		}
	}
	if removed > 0 {
		s.log.Info("vault: removed orphaned attachment files", "count", removed)
	}
	return nil
}
