// Package vaulttest does what a Bitwarden-compatible app does on the client
// side, so tests can register, sign in and store items like a real app:
// key derivation (PBKDF2-SHA256), the master password hash, HKDF key
// stretching and AES-256-CBC + HMAC-SHA256 "encrypted strings" (type 2).
// It follows the publicly documented scheme. Only tests import it.
package vaulttest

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
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Key is a 64-byte symmetric key: 32 for AES, 32 for the HMAC.
type Key struct{ Enc, Mac []byte }

// MasterKey derives the master key from the password, salted with the
// lowercased email.
func MasterKey(password, email string, iterations int) []byte {
	k, err := pbkdf2.Key(sha256.New, password, []byte(strings.ToLower(strings.TrimSpace(email))), iterations, 32)
	if err != nil {
		panic(err)
	}
	return k
}

// PasswordHash is what the app sends to the server instead of the password.
func PasswordHash(masterKey []byte, password string) string {
	h, err := pbkdf2.Key(sha256.New, string(masterKey), []byte(password), 1, 32)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(h)
}

// Stretch turns the master key into an encryption and a MAC key (HKDF-Expand).
func Stretch(masterKey []byte) Key {
	enc, err1 := hkdf.Expand(sha256.New, masterKey, "enc", 32)
	mac, err2 := hkdf.Expand(sha256.New, masterKey, "mac", 32)
	if err1 != nil || err2 != nil {
		panic("hkdf")
	}
	return Key{Enc: enc, Mac: mac}
}

// NewKey makes a random 64-byte key (a user key or an item key).
func NewKey() Key {
	b := make([]byte, 64)
	rand.Read(b)
	return Key{Enc: b[:32], Mac: b[32:]}
}

func (k Key) Bytes() []byte { return append(append([]byte{}, k.Enc...), k.Mac...) }

// KeyFrom splits 64 bytes into a Key.
func KeyFrom(b []byte) (Key, error) {
	if len(b) != 64 {
		return Key{}, fmt.Errorf("key is %d bytes, not 64", len(b))
	}
	return Key{Enc: b[:32], Mac: b[32:]}, nil
}

// Encrypt makes an encrypted string: "2.<iv>|<ciphertext>|<mac>".
func Encrypt(k Key, plain []byte) string {
	iv := make([]byte, 16)
	rand.Read(iv)
	block, _ := aes.NewCipher(k.Enc)
	pad := 16 - len(plain)%16
	data := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	ct := make([]byte, len(data))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ct, data)
	m := hmac.New(sha256.New, k.Mac)
	m.Write(iv)
	m.Write(ct)
	enc := base64.StdEncoding.EncodeToString
	return "2." + enc(iv) + "|" + enc(ct) + "|" + enc(m.Sum(nil))
}

// EncryptString encrypts text.
func EncryptString(k Key, s string) string { return Encrypt(k, []byte(s)) }

// Decrypt opens an encrypted string, checking its MAC.
func Decrypt(k Key, s string) ([]byte, error) {
	typ, rest, ok := strings.Cut(s, ".")
	if !ok || typ != "2" {
		return nil, errors.New("not a type 2 encrypted string")
	}
	parts := strings.Split(rest, "|")
	if len(parts) != 3 {
		return nil, errors.New("malformed encrypted string")
	}
	var raw [3][]byte
	for i, p := range parts {
		b, err := base64.StdEncoding.DecodeString(p)
		if err != nil {
			return nil, err
		}
		raw[i] = b
	}
	iv, ct, mac := raw[0], raw[1], raw[2]
	m := hmac.New(sha256.New, k.Mac)
	m.Write(iv)
	m.Write(ct)
	if !hmac.Equal(mac, m.Sum(nil)) {
		return nil, errors.New("wrong key or tampered data (MAC mismatch)")
	}
	if len(ct) == 0 || len(ct)%16 != 0 || len(iv) != 16 {
		return nil, errors.New("bad ciphertext length")
	}
	block, _ := aes.NewCipher(k.Enc)
	pt := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(pt, ct)
	pad := int(pt[len(pt)-1])
	if pad < 1 || pad > 16 || pad > len(pt) {
		return nil, errors.New("bad padding")
	}
	return pt[:len(pt)-pad], nil
}

// DecryptString opens an encrypted string as text.
func DecryptString(k Key, s string) (string, error) {
	b, err := Decrypt(k, s)
	return string(b), err
}

// Account is everything an app makes when creating an account.
type Account struct {
	Email, Password string
	Iterations      int
	MasterKey       []byte
	UserKey         Key
	PrivateKey      *rsa.PrivateKey

	PasswordHash        string // sent to sign in
	ProtectedUserKey    string // the user key, encrypted with the stretched master key
	PublicKey           string // base64 SPKI DER
	EncryptedPrivateKey string // PKCS#8 DER, encrypted with the user key
}

// NewAccount generates an account's keys the way the apps do.
func NewAccount(email, password string, iterations int) Account {
	a := Account{Email: email, Password: password, Iterations: iterations}
	a.MasterKey = MasterKey(password, email, iterations)
	a.PasswordHash = PasswordHash(a.MasterKey, password)
	a.UserKey = NewKey()
	a.ProtectedUserKey = Encrypt(Stretch(a.MasterKey), a.UserKey.Bytes())
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	a.PrivateKey = priv
	pub, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	a.PublicKey = base64.StdEncoding.EncodeToString(pub)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	a.EncryptedPrivateKey = Encrypt(a.UserKey, der)
	return a
}

// Unlock recovers the user key from what the server returns at sign-in.
func Unlock(password, email string, iterations int, protectedUserKey string) (Key, error) {
	b, err := Decrypt(Stretch(MasterKey(password, email, iterations)), protectedUserKey)
	if err != nil {
		return Key{}, err
	}
	return KeyFrom(b)
}

// TOTP is an authenticator app's code (RFC 6238: HMAC-SHA1, 6 digits) for
// a base32 secret at a 30-second time step.
func TOTP(secret string, step int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		panic(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	h := m.Sum(nil)
	off := h[len(h)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(h[off:off+4])&0x7fffffff)%1_000_000)
}

// RSAWrap encrypts data for a public key (base64 SPKI) the way the apps
// share keys: RSA-OAEP with SHA-1, as "4.<base64>".
func RSAWrap(publicKey string, data []byte) string {
	der, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		panic(err)
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		panic(err)
	}
	ct, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, k.(*rsa.PublicKey), data, nil)
	if err != nil {
		panic(err)
	}
	return "4." + base64.StdEncoding.EncodeToString(ct)
}

// RSAUnwrap reverses RSAWrap with a private key.
func RSAUnwrap(priv *rsa.PrivateKey, s string) ([]byte, error) {
	b64, ok := strings.CutPrefix(s, "4.")
	if !ok {
		return nil, errors.New("not an RSA-OAEP encrypted string")
	}
	ct, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	return rsa.DecryptOAEP(sha1.New(), nil, priv, ct, nil)
}

// Org is what the creator's browser makes for a new organization.
type Org struct {
	Key        Key    // the organization key
	PublicKey  string // base64 SPKI
	PrivateKey string // PKCS#8, encrypted with the organization key
}

// NewOrg generates an organization's keys.
func NewOrg() Org {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	pub, _ := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	der, _ := x509.MarshalPKCS8PrivateKey(priv)
	k := NewKey()
	return Org{Key: k, PublicKey: base64.StdEncoding.EncodeToString(pub), PrivateKey: Encrypt(k, der)}
}
