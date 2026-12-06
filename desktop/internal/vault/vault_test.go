package vault

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// account builds a vault the way the apps do: a master key from the
// password, a random user key wrapped by it, an RSA key pair.
type account struct {
	email, password string
	kdf             KDF
	userKey         symKey
	priv            *rsa.PrivateKey
	backup          *Backup
}

func newAccount(t *testing.T, email, password string, kdf KDF) *account {
	t.Helper()
	mk, err := deriveKey(password, masterSalt(email), kdf)
	if err != nil {
		t.Fatal(err)
	}
	uk := randomKey()
	priv, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	return &account{
		email: email, password: password, kdf: kdf, userKey: uk, priv: priv,
		backup: &Backup{
			Format: Format, Version: 1, Email: email, KDF: kdf,
			UserKey: stretch(mk).encrypt(uk.bytes()), PrivateKey: uk.encrypt(der),
		},
	}
}

func (a *account) parse(t *testing.T) *Backup {
	t.Helper()
	data, err := json.Marshal(a.backup)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func login(k symKey, name, user, pass, uri string) map[string]any {
	return map[string]any{
		"id": "c-" + name, "type": 1, "name": k.encrypt([]byte(name)), "notes": nil, "favorite": false, "reprompt": 0,
		"organizationId": nil, "folderId": nil, "key": nil, "deletedDate": nil,
		"creationDate": "2026-12-01T10:00:00.000Z", "revisionDate": "2026-12-02T10:00:00.000Z",
		"login": map[string]any{
			"username": k.encrypt([]byte(user)), "password": k.encrypt([]byte(pass)), "totp": nil,
			"uri":  k.encrypt([]byte(uri)),
			"uris": []any{map[string]any{"uri": k.encrypt([]byte(uri)), "match": nil, "uriChecksum": k.encrypt([]byte("x"))}},
		},
		"fields": []any{map[string]any{"name": k.encrypt([]byte("pin")), "value": k.encrypt([]byte("1234")), "type": 1}},
		"secureNote": nil, "card": nil, "identity": nil, "sshKey": nil,
		"attachments":     []any{map[string]any{"id": "a1", "fileName": k.encrypt([]byte("f.txt")), "key": k.encrypt([]byte("k"))}},
		"permissions":     map[string]any{"delete": true, "restore": true},
		"passwordHistory": nil, "object": "cipherDetails", "edit": true, "viewPassword": true,
	}
}

func items(t *testing.T, plain map[string]any) map[string]map[string]any {
	t.Helper()
	data, _ := json.Marshal(plain)
	var v struct {
		Items []map[string]any `json:"items"`
	}
	json.Unmarshal(data, &v)
	out := map[string]map[string]any{}
	for _, it := range v.Items {
		out[it["name"].(string)] = it
	}
	return out
}

func TestOpenExportRestore(t *testing.T) {
	a := newAccount(t, "Alice@Example.com ", "correct horse", KDF{Type: kdfPBKDF2, Iterations: 600_000})

	// A personal item, one with its own item key, one in a shared vault,
	// one in the trash; a folder.
	folderName := a.userKey.encrypt([]byte("Work"))
	a.backup.Folders = []Folder{{ID: "f1", Name: folderName}}
	plainItem := login(a.userKey, "Mail", "alice", "s3cret", "https://mail.example.com")
	plainItem["folderId"] = "f1"

	ik := randomKey()
	keyed := login(ik, "Bank", "a.l", "b4nk", "https://bank.example.com")
	keyed["key"] = a.userKey.encrypt(ik.bytes())

	ok := randomKey()
	wrapped, _ := rsa.EncryptOAEP(sha1.New(), rand.Reader, &a.priv.PublicKey, ok.bytes(), nil)
	a.backup.Orgs = []Org{{ID: "o1", Name: "Family", Key: "4." + base64.StdEncoding.EncodeToString(wrapped)}}
	shared := login(ok, "Wifi", "home", "shared-pass", "")
	shared["organizationId"], shared["collectionIds"] = "o1", []any{"col1"}

	trashed := login(a.userKey, "Old", "x", "y", "")
	trashed["deletedDate"] = "2026-12-03T10:00:00.000Z"

	a.backup.Ciphers = []map[string]any{plainItem, keyed, shared, trashed}
	b := a.parse(t)

	if _, err := b.Open("wrong horse"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	o, err := b.Open("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if s := b.Summary(); s.Items != 3 || s.Trashed != 1 || s.Shared != 1 || s.Folders != 1 {
		t.Fatalf("summary: %+v", s)
	}

	plain, problems := o.Export()
	if len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	got := items(t, plain)
	if len(got) != 3 {
		t.Fatalf("items: %v", got)
	}
	if _, has := got["Old"]; has {
		t.Fatal("trashed item exported")
	}
	mail := got["Mail"]
	l := mail["login"].(map[string]any)
	if l["username"] != "alice" || l["password"] != "s3cret" || mail["folderId"] != "f1" {
		t.Fatalf("mail: %v", mail)
	}
	if _, has := l["uri"]; has {
		t.Fatal("legacy uri exported")
	}
	if u := l["uris"].([]any)[0].(map[string]any); u["uri"] != "https://mail.example.com" || u["uriChecksum"] != nil {
		t.Fatalf("uris: %v", u)
	}
	if f := mail["fields"].([]any)[0].(map[string]any); f["name"] != "pin" || f["value"] != "1234" || f["type"] != float64(1) {
		t.Fatalf("fields: %v", f)
	}
	for _, k := range []string{"attachments", "key", "permissions", "edit", "object"} {
		if _, has := mail[k]; has {
			t.Fatalf("%s exported", k)
		}
	}
	if got["Bank"]["login"].(map[string]any)["password"] != "b4nk" {
		t.Fatalf("item key: %v", got["Bank"])
	}
	if w := got["Wifi"]; w["login"].(map[string]any)["password"] != "shared-pass" || w["organizationId"] != nil || w["collectionIds"] != nil {
		t.Fatalf("shared: %v", w)
	}
	if fs := plain["folders"].([]any); len(fs) != 1 || fs[0].(map[string]any)["name"] != "Work" {
		t.Fatalf("folders: %v", fs)
	}

	// Password-protected export opens with its password only.
	prot, err := ProtectExport(plain, "export pw")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenProtectedExport(prot, "nope"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("protected, wrong password: %v", err)
	}
	back, err := OpenProtectedExport(prot, "export pw")
	if err != nil || len(items(t, back)) != 3 {
		t.Fatalf("protected: %v %v", back, err)
	}

	// Restore into another account (Argon2id): readable with its key only,
	// trash left out, folder kept.
	m, p := 64, 4
	target := newAccount(t, "alice@example.com", "new password", KDF{Type: kdfArgon2id, Iterations: 3, Memory: &m, Parallelism: &p})
	to, err := target.parse(t).Open("new password")
	if err != nil {
		t.Fatal(err)
	}
	imp, problems := o.RestoreTo(to)
	if len(problems) != 0 || len(imp.Ciphers) != 3 || len(imp.Folders) != 1 {
		t.Fatalf("restore: %+v %v", imp, problems)
	}
	if name, err := target.userKey.decryptString(imp.Folders[0].Name); err != nil || name != "Work" {
		t.Fatalf("folder: %q %v", name, err)
	}
	if len(imp.Relationships) != 1 || imp.Relationships[0] != (Relationship{Key: 0, Value: 0}) {
		t.Fatalf("relationships: %v", imp.Relationships)
	}
	// A target with a "Work" folder already gets the item put there.
	target.backup.Folders = []Folder{{ID: "tf", Name: target.userKey.encrypt([]byte("Work"))}}
	to2, _ := target.parse(t).Open("new password")
	imp2, _ := o.RestoreTo(to2)
	if len(imp2.Folders) != 0 || len(imp2.Relationships) != 0 || imp2.Ciphers[0]["folderId"] != "tf" {
		t.Fatalf("existing folder: %+v", imp2)
	}
	for _, c := range imp.Ciphers {
		for _, k := range []string{"id", "organizationId", "key", "folderId", "attachments", "collectionIds"} {
			if _, has := c[k]; has {
				t.Fatalf("restored item has %s: %v", k, c)
			}
		}
		name, err := target.userKey.decryptString(c["name"].(string))
		if err != nil {
			t.Fatalf("restored name: %v", err)
		}
		pw := c["login"].(map[string]any)["password"].(string)
		if _, err := a.userKey.decrypt(pw); err == nil {
			t.Fatal("restored with the old key")
		}
		if want := map[string]string{"Mail": "s3cret", "Bank": "b4nk", "Wifi": "shared-pass"}[name]; want == "" {
			t.Fatalf("unexpected item %q", name)
		} else if got, _ := target.userKey.decryptString(pw); got != want {
			t.Fatalf("%s password %q", name, got)
		}
	}
	if o.Hash == "" || o.Hash == to.Hash {
		t.Fatal("hashes")
	}
}

// The master password hash matches an independent implementation
// (Python's hashlib: PBKDF2-SHA256 of the password, 100,000 rounds, then
// one round of the master key salted with the password).
func TestPasswordHashVector(t *testing.T) {
	mk, err := deriveKey("password", masterSalt("user@example.com"), KDF{Type: kdfPBKDF2, Iterations: 100_000})
	if err != nil {
		t.Fatal(err)
	}
	if got := passwordHash(mk, "password"); got != wantHashVector {
		t.Fatalf("hash %s", got)
	}
}

const wantHashVector = "za89bL+7LE7tJgaGs8w1lbSuz+ugswxjkBf2DVS/hLU="

func TestUnreadableItemIsReported(t *testing.T) {
	a := newAccount(t, "a@example.com", "pw", KDF{Type: kdfPBKDF2, Iterations: 5000})
	good := login(a.userKey, "Good", "u", "p", "")
	bad := login(randomKey(), "Bad", "u", "p", "")
	a.backup.Ciphers = []map[string]any{good, bad}
	o, err := a.parse(t).Open("pw")
	if err != nil {
		t.Fatal(err)
	}
	plain, problems := o.Export()
	if len(problems) != 1 || problems[0].ID != "c-Bad" || len(items(t, plain)) != 1 {
		t.Fatalf("problems %v", problems)
	}
}

func TestParseRejectsOtherFiles(t *testing.T) {
	for _, in := range []string{`{}`, `{"format":"other","version":1}`, `{"format":"kumokeep-vault-backup","version":2}`, `nope`} {
		if _, err := Parse([]byte(in)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestStoreRetention(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "vault-backups")}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	// Two a day for 400 days.
	for d := 0; d < 400; d++ {
		for _, h := range []int{3, 9} {
			if _, err := s.Save([]byte("{}"), now.AddDate(0, 0, -d).Add(time.Duration(h-12)*time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if info, _ := os.Stat(s.Dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", info.Mode())
	}
	if _, err := s.Prune(now); err != nil {
		t.Fatal(err)
	}
	files, _ := s.List()
	days := map[string]bool{}
	months := map[string]bool{}
	for _, f := range files {
		if now.Sub(f.Time) <= KeepDaily {
			days[f.Time.Format("2006-01-02")] = true
		} else {
			months[f.Time.Format("2006-01")] = true
		}
		if info, _ := os.Stat(f.Path); info.Mode().Perm() != 0o600 {
			t.Fatalf("file mode %v", info.Mode())
		}
	}
	// 30 or 31 days (today's included), one file each; then one per month
	// back to 12 months ago.
	daily := len(files) - len(months)
	if daily != len(days) || len(days) < 30 || len(days) > 31 {
		t.Fatalf("daily: %d files, %d days", daily, len(days))
	}
	if len(months) < 11 || len(months) > 12 {
		t.Fatalf("monthly: %v", months)
	}
	if files[0].Time.Hour() != 9 {
		t.Fatalf("newest kept: %v", files[0].Time)
	}
	for _, f := range files {
		if f.Time.Before(now.AddDate(0, -KeepMonthly, 0)) {
			t.Fatalf("too old: %v", f.Time)
		}
	}
}
