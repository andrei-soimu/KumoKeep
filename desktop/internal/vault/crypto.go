// Package vault opens the password vault backups the daemon downloads
// (GET /api/v1/vault/backup): it derives the keys from the master password
// as the Bitwarden-compatible apps do, decrypts locally, and turns a backup
// into an export file or into items re-encrypted for another vault. The
// server never sees the master password or the decrypted data, and nothing
// decrypted is written to disk except an export the user asks for.
// See docs/ARCHITECTURE.md#password-backups.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

var (
	// ErrWrongPassword: the master password doesn't open the vault (or the
	// export password doesn't open the export).
	ErrWrongPassword = errors.New("wrong password")
	// ErrUnsupported: a key type or setting this client doesn't handle.
	ErrUnsupported = errors.New("unsupported vault format")
	errBadEncString = errors.New("malformed encrypted value")
	errMAC          = errors.New("encrypted value failed its integrity check")
)

// KDF is how a key is derived from a password.
type KDF struct {
	Type        int  `json:"type"` // 0 PBKDF2-SHA256, 1 Argon2id
	Iterations  int  `json:"iterations"`
	Memory      *int `json:"memory"`      // Argon2id, MiB
	Parallelism *int `json:"parallelism"` // Argon2id
}

const (
	kdfPBKDF2   = 0
	kdfArgon2id = 1
)

// deriveKey turns a password into a 32-byte key. For master keys the salt
// is the account's email, lowercased.
func deriveKey(password, salt string, k KDF) ([]byte, error) {
	switch k.Type {
	case kdfPBKDF2:
		if k.Iterations < 5000 || k.Iterations > 2_000_000 {
			return nil, fmt.Errorf("%w: PBKDF2 with %d iterations", ErrUnsupported, k.Iterations)
		}
		return pbkdf2.Key(sha256.New, password, []byte(salt), k.Iterations, 32)
	case kdfArgon2id:
		if k.Memory == nil || k.Parallelism == nil || k.Iterations < 1 || k.Iterations > 10 ||
			*k.Memory < 15 || *k.Memory > 1024 || *k.Parallelism < 1 || *k.Parallelism > 16 {
			return nil, fmt.Errorf("%w: Argon2id settings", ErrUnsupported)
		}
		s := sha256.Sum256([]byte(salt))
		return argon2.IDKey([]byte(password), s[:], uint32(k.Iterations), uint32(*k.Memory)*1024, uint8(*k.Parallelism), 32), nil
	}
	return nil, fmt.Errorf("%w: key derivation type %d", ErrUnsupported, k.Type)
}

// masterSalt is the salt for an account's master key.
func masterSalt(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// passwordHash is what the server checks instead of the master password:
// one PBKDF2 round of the master key, salted with the password.
func passwordHash(masterKey []byte, password string) string {
	h, _ := pbkdf2.Key(sha256.New, string(masterKey), []byte(password), 1, 32)
	return base64.StdEncoding.EncodeToString(h)
}

// symKey is a 64-byte key: AES-256 for encryption, HMAC-SHA256 for
// integrity.
type symKey struct{ enc, mac []byte }

func newSymKey(b []byte) (symKey, error) {
	if len(b) != 64 {
		return symKey{}, fmt.Errorf("%w: a %d-byte key", ErrUnsupported, len(b))
	}
	return symKey{enc: b[:32], mac: b[32:]}, nil
}

func (k symKey) bytes() []byte { return append(append([]byte{}, k.enc...), k.mac...) }

// stretch expands a derived 32-byte key into a symKey (HKDF-Expand with
// the infos "enc" and "mac").
func stretch(key []byte) symKey {
	enc, _ := hkdf.Expand(sha256.New, key, "enc", 32)
	mac, _ := hkdf.Expand(sha256.New, key, "mac", 32)
	return symKey{enc: enc, mac: mac}
}

func randomKey() symKey {
	b := make([]byte, 64)
	rand.Read(b)
	k, _ := newSymKey(b)
	return k
}

// isEncString reports whether s looks like a type 2 encrypted value
// ("2.iv|data|mac"). Plain values in items (ids, dates, numbers) never do.
func isEncString(s string) bool {
	if !strings.HasPrefix(s, "2.") {
		return false
	}
	parts := strings.Split(s[2:], "|")
	return len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != ""
}

// decrypt opens a type 2 value: AES-256-CBC with HMAC-SHA256 over iv|data.
func (k symKey) decrypt(s string) ([]byte, error) {
	if !strings.HasPrefix(s, "2.") {
		if i := strings.IndexByte(s, '.'); i > 0 {
			return nil, fmt.Errorf("%w: encryption type %s", ErrUnsupported, s[:i])
		}
		return nil, errBadEncString
	}
	parts := strings.Split(s[2:], "|")
	if len(parts) != 3 {
		return nil, errBadEncString
	}
	var raw [3][]byte
	for i, p := range parts {
		b, err := base64.StdEncoding.DecodeString(p)
		if err != nil {
			return nil, errBadEncString
		}
		raw[i] = b
	}
	iv, data, mac := raw[0], raw[1], raw[2]
	m := hmac.New(sha256.New, k.mac)
	m.Write(iv)
	m.Write(data)
	if !hmac.Equal(m.Sum(nil), mac) {
		return nil, errMAC
	}
	if len(iv) != aes.BlockSize || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errBadEncString
	}
	block, _ := aes.NewCipher(k.enc)
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	return unpad(out)
}

func (k symKey) decryptString(s string) (string, error) {
	b, err := k.decrypt(s)
	return string(b), err
}

// encrypt makes a type 2 value.
func (k symKey) encrypt(plain []byte) string {
	iv := make([]byte, aes.BlockSize)
	rand.Read(iv)
	block, _ := aes.NewCipher(k.enc)
	data := pad(plain)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data, data)
	m := hmac.New(sha256.New, k.mac)
	m.Write(iv)
	m.Write(data)
	b64 := base64.StdEncoding.EncodeToString
	return "2." + b64(iv) + "|" + b64(data) + "|" + b64(m.Sum(nil))
}

func pad(b []byte) []byte {
	n := aes.BlockSize - len(b)%aes.BlockSize
	return append(append([]byte{}, b...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func unpad(b []byte) ([]byte, error) {
	n := int(b[len(b)-1])
	if n == 0 || n > aes.BlockSize || n > len(b) {
		return nil, errBadEncString
	}
	if subtle.ConstantTimeCompare(b[len(b)-n:], bytes.Repeat([]byte{byte(n)}, n)) != 1 {
		return nil, errBadEncString
	}
	return b[:len(b)-n], nil
}

// rsaDecrypt opens a key wrapped with the user's public key: type 4
// (RSA-OAEP with SHA-1, what the apps make), type 3 (with SHA-256), and
// the old types 6 and 5 with a MAC, which is ignored as the apps do.
func rsaDecrypt(priv *rsa.PrivateKey, s string) ([]byte, error) {
	i := strings.IndexByte(s, '.')
	if i < 0 {
		return nil, errBadEncString
	}
	typ, body := s[:i], s[i+1:]
	if j := strings.IndexByte(body, '|'); j >= 0 {
		body = body[:j]
	}
	data, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return nil, errBadEncString
	}
	switch typ {
	case "4", "6":
		return rsa.DecryptOAEP(sha1.New(), nil, priv, data, nil)
	case "3", "5":
		return rsa.DecryptOAEP(sha256.New(), nil, priv, data, nil)
	}
	return nil, fmt.Errorf("%w: encryption type %s", ErrUnsupported, typ)
}

func parsePrivateKey(der []byte) (*rsa.PrivateKey, error) {
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: private key: %v", ErrUnsupported, err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: private key isn't RSA", ErrUnsupported)
	}
	return rk, nil
}
