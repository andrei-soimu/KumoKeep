package vault

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// Format is the backup file's "format" field.
const Format = "kumokeep-vault-backup"

// Backup is a backup file as the server makes it: everything still
// encrypted. Items are kept as generic JSON, so fields the apps add later
// survive into exports.
type Backup struct {
	Format      string           `json:"format"`
	Version     int              `json:"version"`
	CreatedAt   time.Time        `json:"created_at"`
	Email       string           `json:"email"`
	KDF         KDF              `json:"kdf"`
	UserKey     string           `json:"user_key"`
	PrivateKey  string           `json:"private_key"`
	Orgs        []Org            `json:"orgs"`
	Folders     []Folder         `json:"folders"`
	Collections []Collection     `json:"collections"`
	Ciphers     []map[string]any `json:"ciphers"`
}

type Org struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"` // wrapped with the user's public key
}

type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"` // encrypted with the user key
}

type Collection struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organizationId"`
	Name           string `json:"name"` // encrypted with the organization key
}

// Parse reads a backup file.
func Parse(data []byte) (*Backup, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber() // numbers go back out exactly as they came
	var b Backup
	if err := d.Decode(&b); err != nil || b.Format != Format {
		return nil, fmt.Errorf("%w: not a KumoKeep vault backup", ErrUnsupported)
	}
	if b.Version != 1 {
		return nil, fmt.Errorf("%w: backup version %d", ErrUnsupported, b.Version)
	}
	return &b, nil
}

// Opened is a backup with its keys unlocked.
type Opened struct {
	*Backup
	userKey symKey
	orgKeys map[string]symKey
	// Hash is the master password's hash, which the server checks before
	// a restore into this account.
	Hash string
}

// Open unlocks the backup with the master password it was made under.
func (b *Backup) Open(masterPassword string) (*Opened, error) {
	mk, err := deriveKey(masterPassword, masterSalt(b.Email), b.KDF)
	if err != nil {
		return nil, err
	}
	raw, err := stretch(mk).decrypt(b.UserKey)
	if errors.Is(err, errMAC) {
		return nil, ErrWrongPassword
	}
	if err != nil {
		return nil, fmt.Errorf("user key: %w", err)
	}
	uk, err := newSymKey(raw)
	if err != nil {
		return nil, err
	}
	o := &Opened{Backup: b, userKey: uk, orgKeys: map[string]symKey{}, Hash: passwordHash(mk, masterPassword)}
	if len(b.Orgs) > 0 {
		der, err := uk.decrypt(b.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		priv, err := parsePrivateKey(der)
		if err != nil {
			return nil, err
		}
		for _, org := range b.Orgs {
			if k, err := orgKey(priv, org.Key); err == nil {
				o.orgKeys[org.ID] = k
			} // else: its items are reported as unreadable
		}
	}
	return o, nil
}

func orgKey(priv *rsa.PrivateKey, wrapped string) (symKey, error) {
	raw, err := rsaDecrypt(priv, wrapped)
	if err != nil {
		return symKey{}, err
	}
	return newSymKey(raw)
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// itemKey is the key an item's fields are encrypted with: its own key if
// it has one (unwrapped with the user's or its vault's key), or else that
// key itself.
func (o *Opened) itemKey(c map[string]any) (symKey, error) {
	k := o.userKey
	if org := str(c, "organizationId"); org != "" {
		var ok bool
		if k, ok = o.orgKeys[org]; !ok {
			return symKey{}, fmt.Errorf("no key for shared vault %s", org)
		}
	}
	if wrapped := str(c, "key"); wrapped != "" {
		raw, err := k.decrypt(wrapped)
		if err != nil {
			return symKey{}, fmt.Errorf("item key: %w", err)
		}
		return newSymKey(raw)
	}
	return k, nil
}

// walk copies v, passing every encrypted string through fn.
func walk(v any, fn func(string) (any, error)) (any, error) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			y, err := walk(x, fn)
			if err != nil {
				return nil, err
			}
			out[k] = y
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			y, err := walk(x, fn)
			if err != nil {
				return nil, err
			}
			out[i] = y
		}
		return out, nil
	case string:
		if isEncString(t) {
			return fn(t)
		}
	}
	return v, nil
}

// typeKeys are the per-type parts of an item.
var typeKeys = []string{"login", "secureNote", "card", "identity", "sshKey"}

// itemFields picks the parts of an item that describe it (not the server's
// bookkeeping: permissions, attachments, keys).
func itemFields(c map[string]any, extra ...string) map[string]any {
	out := map[string]any{}
	keep := append([]string{"type", "name", "notes", "favorite", "reprompt", "fields", "passwordHistory"}, extra...)
	for _, k := range keep {
		if v, ok := c[k]; ok {
			out[k] = v
		}
	}
	for _, k := range typeKeys {
		if v, ok := c[k]; ok && v != nil {
			out[k] = v
		}
	}
	if login, ok := out["login"].(map[string]any); ok {
		l := make(map[string]any, len(login))
		for k, v := range login {
			if k != "uri" { // the old single field, a copy of uris[0]
				l[k] = v
			}
		}
		if uris, ok := l["uris"].([]any); ok {
			clean := make([]any, len(uris))
			for i, u := range uris {
				if um, ok := u.(map[string]any); ok {
					cu := map[string]any{}
					for k, v := range um {
						if k != "uriChecksum" { // made by the app from the plain URI
							cu[k] = v
						}
					}
					clean[i] = cu
				} else {
					clean[i] = u
				}
			}
			l["uris"] = clean
		}
		out["login"] = l
	}
	return out
}

// Problem is an item that couldn't be decrypted.
type Problem struct {
	ID  string `json:"id"`
	Err string `json:"error"`
}

// Export is the backup decrypted, in the JSON format the apps import
// ("Bitwarden (json)"). Items from shared vaults become personal items;
// items in the trash are left out, as in the apps' own exports (importing
// would bring them back as live items).
func (o *Opened) Export() (plain map[string]any, problems []Problem) {
	folders := []any{}
	for _, f := range o.Folders {
		name, err := o.userKey.decryptString(f.Name)
		if err != nil {
			problems = append(problems, Problem{ID: f.ID, Err: "folder name: " + err.Error()})
			continue
		}
		folders = append(folders, map[string]any{"id": f.ID, "name": name})
	}
	items := []any{}
	for _, c := range o.Ciphers {
		if c["deletedDate"] != nil {
			continue
		}
		item, err := o.decryptItem(c)
		if err != nil {
			problems = append(problems, Problem{ID: str(c, "id"), Err: err.Error()})
			continue
		}
		items = append(items, item)
	}
	return map[string]any{"encrypted": false, "folders": folders, "items": items}, problems
}

func (o *Opened) decryptItem(c map[string]any) (map[string]any, error) {
	k, err := o.itemKey(c)
	if err != nil {
		return nil, err
	}
	fields := itemFields(c, "id", "folderId", "creationDate", "revisionDate")
	fields["organizationId"], fields["collectionIds"] = nil, nil
	out, err := walk(fields, func(s string) (any, error) { return k.decryptString(s) })
	if err != nil {
		return nil, err
	}
	return out.(map[string]any), nil
}

// exportKDF protects password-protected exports, as the apps' default.
var exportKDF = KDF{Type: kdfPBKDF2, Iterations: 600_000}

// ProtectExport encrypts an export with a password, in the apps'
// "password protected" export format, which they import with that
// password.
func ProtectExport(plain map[string]any, password string) ([]byte, error) {
	data, err := json.Marshal(plain)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	saltStr := base64.StdEncoding.EncodeToString(salt)
	dk, err := deriveKey(password, saltStr, exportKDF)
	if err != nil {
		return nil, err
	}
	k := stretch(dk)
	return json.MarshalIndent(map[string]any{
		"encrypted": true, "passwordProtected": true, "salt": saltStr,
		"kdfType": exportKDF.Type, "kdfIterations": exportKDF.Iterations, "kdfMemory": nil, "kdfParallelism": nil,
		"encKeyValidation_DO_NOT_EDIT": k.encrypt([]byte(newUUID())),
		"data":                         k.encrypt(data),
	}, "", "  ")
}

// OpenProtectedExport decrypts a password-protected export (for tests and
// for checking an export just written).
func OpenProtectedExport(data []byte, password string) (map[string]any, error) {
	var f struct {
		Salt          string `json:"salt"`
		KdfType       int    `json:"kdfType"`
		KdfIterations int    `json:"kdfIterations"`
		Validation    string `json:"encKeyValidation_DO_NOT_EDIT"`
		Data          string `json:"data"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, err
	}
	dk, err := deriveKey(password, f.Salt, KDF{Type: f.KdfType, Iterations: f.KdfIterations})
	if err != nil {
		return nil, err
	}
	k := stretch(dk)
	if _, err := k.decrypt(f.Validation); err != nil {
		return nil, ErrWrongPassword
	}
	plain, err := k.decrypt(f.Data)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(plain, &out)
}

func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Import is items and folders for POST /api/v1/vault/restore, encrypted
// for the target vault.
type Import struct {
	Ciphers       []map[string]any `json:"ciphers"`
	Folders       []ImportFolder   `json:"folders"`
	Relationships []Relationship   `json:"folderRelationships"`
}

type ImportFolder struct {
	Name string `json:"name"`
}

type Relationship struct {
	Key   int `json:"key"`   // index into Ciphers
	Value int `json:"value"` // index into Folders
}

// RestoreTo re-encrypts the backup's items (not those in its trash) and
// folders with the target vault's user key, as new personal items. Items
// go into the target's folder of the same name if it has one. Shared items
// become personal ones; attachments aren't in backups.
func (o *Opened) RestoreTo(target *Opened) (Import, []Problem) {
	var (
		imp      = Import{Ciphers: []map[string]any{}, Folders: []ImportFolder{}, Relationships: []Relationship{}}
		problems []Problem
		folderIx = map[string]int{}    // backup folder → new folder
		existing = map[string]string{} // backup folder → target folder
		byName   = map[string]string{} // target folder name → id
	)
	for _, f := range target.Folders {
		if name, err := target.userKey.decryptString(f.Name); err == nil {
			byName[name] = f.ID
		}
	}
	for _, f := range o.Folders {
		name, err := o.userKey.decrypt(f.Name)
		if err != nil {
			problems = append(problems, Problem{ID: f.ID, Err: "folder name: " + err.Error()})
			continue
		}
		if id, ok := byName[string(name)]; ok {
			existing[f.ID] = id
			continue
		}
		folderIx[f.ID] = len(imp.Folders)
		imp.Folders = append(imp.Folders, ImportFolder{Name: target.userKey.encrypt(name)})
	}
	for _, c := range o.Ciphers {
		if c["deletedDate"] != nil {
			continue
		}
		k, err := o.itemKey(c)
		if err == nil {
			var v any
			v, err = walk(itemFields(c), func(s string) (any, error) {
				p, err := k.decrypt(s)
				if err != nil {
					return nil, err
				}
				return target.userKey.encrypt(p), nil
			})
			if err == nil {
				item := v.(map[string]any)
				if i, ok := folderIx[str(c, "folderId")]; ok {
					imp.Relationships = append(imp.Relationships, Relationship{Key: len(imp.Ciphers), Value: i})
				} else if id, ok := existing[str(c, "folderId")]; ok {
					item["folderId"] = id
				}
				imp.Ciphers = append(imp.Ciphers, item)
			}
		}
		if err != nil {
			problems = append(problems, Problem{ID: str(c, "id"), Err: err.Error()})
		}
	}
	return imp, problems
}

// Summary counts what a backup holds, for lists.
type Summary struct {
	Items   int `json:"items"`
	Trashed int `json:"trashed"`
	Folders int `json:"folders"`
	Shared  int `json:"shared"` // items from shared vaults
}

func (b *Backup) Summary() Summary {
	s := Summary{Folders: len(b.Folders)}
	for _, c := range b.Ciphers {
		switch {
		case c["deletedDate"] != nil:
			s.Trashed++
		default:
			s.Items++
		}
		if str(c, "organizationId") != "" {
			s.Shared++
		}
	}
	return s
}

// ErrExists: an export never replaces a file.
var ErrExists = errors.New("the file already exists")

// ExportResult is what ExportFile wrote.
type ExportResult struct {
	Items    int       `json:"items"`
	Folders  int       `json:"folders"`
	Problems []Problem `json:"problems,omitempty"`
}

// ExportFile decrypts the backup at backupPath into an import file for the
// apps at out (0600), password-protected unless exportPassword is empty.
func ExportFile(backupPath, masterPassword, out, exportPassword string) (ExportResult, error) {
	data, err := os.ReadFile(backupPath)
	if err != nil {
		return ExportResult{}, err
	}
	b, err := Parse(data)
	if err != nil {
		return ExportResult{}, err
	}
	o, err := b.Open(masterPassword)
	if err != nil {
		return ExportResult{}, err
	}
	plain, problems := o.Export()
	if exportPassword != "" {
		data, err = ProtectExport(plain, exportPassword)
	} else {
		data, err = json.MarshalIndent(plain, "", "  ")
	}
	if err != nil {
		return ExportResult{}, err
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return ExportResult{}, ErrExists
	}
	if err != nil {
		return ExportResult{}, err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out)
		return ExportResult{}, err
	}
	return ExportResult{Items: len(plain["items"].([]any)), Folders: len(plain["folders"].([]any)), Problems: problems}, nil
}
