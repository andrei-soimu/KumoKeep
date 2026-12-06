package vault

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"testing"
)

var fuzzKey, _ = newSymKey(make([]byte, 64))

// Encrypted values come from the server and from backup files. With a
// correct MAC over any IV and data (what a compromised server could send),
// decrypting fails cleanly instead of panicking.
func FuzzDecrypt(f *testing.F) {
	f.Add(make([]byte, 16), make([]byte, 16))
	f.Add(make([]byte, 16), []byte{})
	f.Add([]byte{1}, make([]byte, 32))
	f.Add(make([]byte, 16), make([]byte, 17))
	f.Fuzz(func(t *testing.T, iv, data []byte) {
		m := hmac.New(sha256.New, fuzzKey.mac)
		m.Write(iv)
		m.Write(data)
		b64 := base64.StdEncoding.EncodeToString
		fuzzKey.decrypt("2." + b64(iv) + "|" + b64(data) + "|" + b64(m.Sum(nil)))
	})
}

// Any string: no panic, and isEncString agrees with what decrypt can parse.
func FuzzEncString(f *testing.F) {
	for _, s := range []string{"", "2.", "2.a|b|c", "2.||", "0.abc", "4.xyz|", "2.AAAA|AAAA|AAAA", "plain text", "."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, err := fuzzKey.decrypt(s)
		if err == nil && !isEncString(s) {
			t.Fatalf("decrypted %q, which isn't an encrypted value", s)
		}
	})
}

func FuzzRoundTrip(f *testing.F) {
	f.Add([]byte("secret"))
	f.Add([]byte{})
	f.Add(make([]byte, 16))
	f.Fuzz(func(t *testing.T, plain []byte) {
		got, err := fuzzKey.decrypt(fuzzKey.encrypt(plain))
		if err != nil || string(got) != string(plain) {
			t.Fatalf("round trip: %q -> %q, %v", plain, got, err)
		}
	})
}

// Backup files are opened from disk: parsing never panics.
func FuzzParseBackup(f *testing.F) {
	f.Add([]byte(`{"format":"kumokeep-vault-backup","version":1}`))
	f.Add([]byte(`{"format":"kumokeep-vault-backup","version":2}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`[`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if bk, err := Parse(b); err == nil {
			bk.Summary()
		}
	})
}
