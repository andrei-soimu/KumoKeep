// Package totp implements authenticator codes (TOTP, RFC 6238: HMAC-SHA1,
// 30-second steps, 6 digits), the defaults every authenticator app reads
// from an otpauth:// URI, and the QR code that carries it.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"

	"rsc.io/qr"
)

// Period is the length of a time step, in seconds.
const Period = 30

// B32 is the base32 alphabet authenticator apps expect, without padding.
var B32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns 20 random bytes, the size RFC 4226 recommends.
func NewSecret() []byte {
	b := make([]byte, 20)
	rand.Read(b)
	return b
}

// Code returns the 6-digit code for a time step.
func Code(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	h := m.Sum(nil)
	off := h[len(h)-1] & 0x0f
	v := binary.BigEndian.Uint32(h[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000)
}

// Match returns the time step a code belongs to: the current one or one
// either side (clock drift), and only steps after lastStep, so a code works
// once. Spaces in the code are ignored.
func Match(secret []byte, code string, now time.Time, lastStep int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != 6 {
		return 0, false
	}
	cur := now.Unix() / Period
	for _, st := range []int64{cur - 1, cur, cur + 1} {
		if st > lastStep && hmac.Equal([]byte(Code(secret, st)), []byte(code)) {
			return st, true
		}
	}
	return 0, false
}

// Setup is what a page shows to add a secret to an authenticator app.
type Setup struct {
	Secret    string // base32, for typing in
	URI       string // otpauth://, in the QR code
	QRSize    int
	QRModules string // QRSize×QRSize of "1" (dark) and "0", row by row
}

// NewSetup describes secret for the account name shown in the app.
func NewSetup(secret []byte, issuer, account string) (Setup, error) {
	enc := B32.EncodeToString(secret)
	uri := "otpauth://totp/" + url.PathEscape(issuer+":"+account) + "?" + url.Values{
		"secret": {enc}, "issuer": {issuer}, // SHA-1, 6 digits and 30 s are the defaults
	}.Encode()
	code, err := qr.Encode(uri, qr.M)
	if err != nil {
		return Setup{}, err
	}
	var mods strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				mods.WriteByte('1')
			} else {
				mods.WriteByte('0')
			}
		}
	}
	return Setup{Secret: enc, URI: uri, QRSize: code.Size, QRModules: mods.String()}, nil
}
