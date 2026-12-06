package httpserver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/andrei-soimu/KumoKeep/server/internal/totp"
)

var b64u = base64.RawURLEncoding

// softKey is a passkey in software: it answers WebAuthn ceremonies the way
// a browser and authenticator do (no attestation, P-256 keys).
type softKey struct {
	id      []byte
	key     *ecdsa.PrivateKey
	user    []byte // the user handle it was made for
	counter uint32
	origin  string
}

func newSoftKey(t *testing.T, origin string) *softKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &softKey{id: id, key: k, origin: origin}
}

type ceremony struct {
	Token   string `json:"token"`
	Options struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RP        struct {
				ID string `json:"id"`
			} `json:"rp"`
			RPID string `json:"rpId"`
			User struct {
				ID string `json:"id"`
			} `json:"user"`
			AllowCredentials []struct {
				ID string `json:"id"`
			} `json:"allowCredentials"`
		} `json:"publicKey"`
	} `json:"options"`
}

func (k *softKey) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	return b
}

// flags: user present, user verified, backup eligible and backed up (a
// synced passkey).
const softFlags = 0x01 | 0x04 | 0x08 | 0x10

func (k *softKey) authData(rpID string, extra byte, attested []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	out := append([]byte{}, h[:]...)
	out = append(out, softFlags|extra)
	out = binary.BigEndian.AppendUint32(out, k.counter)
	return append(out, attested...)
}

// create answers registration options.
func (k *softKey) create(t *testing.T, c ceremony) json.RawMessage {
	t.Helper()
	pk := c.Options.PublicKey
	user, err := b64u.DecodeString(pk.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	k.user = user
	x, y := make([]byte, 32), make([]byte, 32)
	k.key.X.FillBytes(x)
	k.key.Y.FillBytes(y)
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		t.Fatal(err)
	}
	att := make([]byte, 16) // AAGUID
	att = binary.BigEndian.AppendUint16(att, uint16(len(k.id)))
	att = append(att, k.id...)
	att = append(att, cose...)
	obj, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(pk.RP.ID, 0x40, att)})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(k.id), "rawId": b64u.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64u.EncodeToString(k.clientData("webauthn.create", pk.Challenge)),
			"attestationObject": b64u.EncodeToString(obj),
			"transports":        []string{"internal"},
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}

// get answers sign-in options.
func (k *softKey) get(t *testing.T, c ceremony) json.RawMessage {
	t.Helper()
	pk := c.Options.PublicKey
	k.counter++
	ad := k.authData(pk.RPID, 0, nil)
	cd := k.clientData("webauthn.get", pk.Challenge)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...)) // ES256 signs the SHA-256
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(k.id), "rawId": b64u.EncodeToString(k.id), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON": b64u.EncodeToString(cd), "authenticatorData": b64u.EncodeToString(ad),
			"signature": b64u.EncodeToString(sig), "userHandle": b64u.EncodeToString(k.user),
		},
		"clientExtensionResults": map[string]any{},
	})
	return b
}

// call sends JSON with the env's cookies and decodes the answer.
func (e *testEnv) call(t *testing.T, method, path string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp := e.do(t, method, path, string(raw), nil)
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *testEnv) ceremony(t *testing.T, path string, body any) ceremony {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp := e.do(t, "POST", path, string(raw), nil)
	if resp.StatusCode != 200 {
		t.Fatalf("%s: %d", path, resp.StatusCode)
	}
	return decodeJSONBody[ceremony](t, resp)
}

// fresh is the env with an empty cookie jar: another browser.
func (e *testEnv) fresh() *testEnv {
	c := *e
	jar, _ := cookiejar.New(nil)
	c.client = &http.Client{Jar: jar}
	return &c
}

func (e *testEnv) signedIn(t *testing.T) bool {
	t.Helper()
	return e.do(t, "GET", "/api/v1/me", "", nil).StatusCode == 200
}

const goodPassword = "a very good password"

// password signs in with the password and returns the pending sign-in.
func (e *testEnv) password(t *testing.T, name string) (token string, methods []any) {
	t.Helper()
	code, res := e.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": name, "password": goodPassword})
	if code != 200 {
		t.Fatalf("login: %d %v", code, res)
	}
	ts, ok := res["second_step"].(map[string]any)
	if !ok {
		t.Fatalf("no second step asked: %v", res)
	}
	if e.signedIn(t) {
		t.Fatal("signed in after the password alone")
	}
	return ts["token"].(string), ts["methods"].([]any)
}

func codes(t *testing.T, res map[string]any) []string {
	t.Helper()
	raw, _ := res["recovery_codes"].([]any)
	out := make([]string, len(raw))
	for i, c := range raw {
		out[i] = c.(string)
	}
	return out
}

func TestTwoStepAuthenticator(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	other := e.fresh()
	if c, _ := other.call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "alice", "password": goodPassword}); c != 200 {
		t.Fatal("second browser")
	}
	if _, me := e.call(t, "GET", "/api/v1/me", nil); me["two_step"] != false {
		t.Fatalf("me: %v", me)
	}

	// Set-up needs the password, then a code from the new secret.
	if c, res := e.call(t, "POST", "/api/v1/account/two-step/totp/setup", map[string]any{"password": "wrong wrong wrong"}); c != 403 || res["error"] != "wrong_password" {
		t.Fatalf("wrong password: %d %v", c, res)
	}
	c, setup := e.call(t, "POST", "/api/v1/account/two-step/totp/setup", map[string]any{"password": goodPassword})
	if c != 200 || !strings.HasPrefix(setup["uri"].(string), "otpauth://totp/KumoKeep:alice?") {
		t.Fatalf("setup: %d %v", c, setup)
	}
	secret, err := totp.B32.DecodeString(setup["secret"].(string))
	if err != nil {
		t.Fatal(err)
	}
	step := time.Now().Unix() / totp.Period
	if c, res := e.call(t, "POST", "/api/v1/account/two-step/totp", map[string]any{"code": totp.Code(secret, step-5)}); c != 401 || res["error"] != "wrong_two_step_code" {
		t.Fatalf("wrong code: %d %v", c, res)
	}
	c, res := e.call(t, "POST", "/api/v1/account/two-step/totp", map[string]any{"code": totp.Code(secret, step)})
	recovery := codes(t, res)
	if c != 200 || len(recovery) != 10 || len(recovery[0]) != 11 {
		t.Fatalf("enable: %d %v", c, res)
	}
	// Turning it on signs out the other browsers, not this one.
	if !e.signedIn(t) || other.signedIn(t) {
		t.Fatal("sessions after turning two-step on")
	}
	if _, me := e.call(t, "GET", "/api/v1/me", nil); me["two_step"] != true {
		t.Fatalf("me: %v", me)
	}

	// Signing in now takes a code; the one used for set-up doesn't work again.
	b := e.fresh()
	token, methods := b.password(t, "alice")
	if len(methods) != 2 || methods[0] != "totp" || methods[1] != "recovery_code" {
		t.Fatalf("methods: %v", methods)
	}
	if c, res := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": totp.Code(secret, step)}); c != 401 || res["error"] != "wrong_two_step_code" {
		t.Fatalf("reused code: %d %v", c, res)
	}
	if c, res := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": totp.Code(secret, step+1)}); c != 200 || res["username"] != "alice" || res["two_step"] != true {
		t.Fatalf("second step: %d %v", c, res)
	}
	if !b.signedIn(t) {
		t.Fatal("not signed in")
	}
	// The pending sign-in is gone once used.
	if c, res := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "recovery_code", "code": recovery[0]}); c != 401 || res["error"] != "login_expired" {
		t.Fatalf("used token: %d %v", c, res)
	}

	// A recovery code signs in once.
	b = e.fresh()
	token, _ = b.password(t, "alice")
	if c, _ := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "recovery_code", "code": strings.ToUpper(recovery[0])}); c != 200 {
		t.Fatalf("recovery code: %d", c)
	}
	b = e.fresh()
	token, _ = b.password(t, "alice")
	if c, _ := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "recovery_code", "code": recovery[0]}); c != 401 {
		t.Fatalf("reused recovery code: %d", c)
	}
	if _, st := e.call(t, "GET", "/api/v1/account/two-step", nil); st["recovery_codes_left"] != 9.0 || st["totp"] != true {
		t.Fatalf("status: %v", st)
	}

	// Five wrong codes end a pending sign-in.
	for i := range 5 {
		if c, _ := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": "000000"}); c != 401 {
			t.Fatalf("attempt %d: %d", i, c)
		}
	}
	if c, res := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": totp.Code(secret, step+1)}); res["error"] != "login_expired" {
		t.Fatalf("after 5 attempts: %d %v", c, res)
	}
	// Signing in again doesn't buy more guesses than the account allows.
	token, _ = b.password(t, "alice")
	for range 3 {
		b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": "000000"})
	}
	token, _ = b.password(t, "alice")
	if c, _ := b.call(t, "POST", "/api/v1/auth/login/second-step", map[string]any{"token": token, "method": "totp", "code": "000000"}); c != 429 {
		t.Fatalf("account limit: %d", c)
	}

	// New recovery codes replace the old; turning the app off removes them.
	c, res = e.call(t, "POST", "/api/v1/account/two-step/recovery-codes", map[string]any{"password": goodPassword})
	if c != 200 || len(codes(t, res)) != 10 {
		t.Fatalf("new codes: %d %v", c, res)
	}
	if c, _ := e.call(t, "POST", "/api/v1/account/two-step/totp/disable", map[string]any{"password": goodPassword}); c != 204 {
		t.Fatalf("disable: %d", c)
	}
	if _, st := e.call(t, "GET", "/api/v1/account/two-step", nil); st["enabled"] != false || st["recovery_codes_left"] != 0.0 {
		t.Fatalf("status after disable: %v", st)
	}
	if c, res := e.fresh().call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "alice", "password": goodPassword}); c != 200 || res["username"] != "alice" {
		t.Fatalf("login without two-step: %d %v", c, res)
	}

	var n int
	e.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE event IN ('two_step.totp_added', 'two_step.totp_removed', 'login.second_step_failed')`).Scan(&n)
	if n < 3 {
		t.Fatalf("audit: %d", n)
	}
}

func TestTwoStepPasskeys(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	// Passkeys need a domain name, not an IP address: the browser here is
	// on localhost.
	host, _ := url.Parse(e.srv.URL)
	origin := "http://localhost:" + host.Port()
	base, _ := url.Parse(origin)
	if err := e.auth.SetRelyingParty(base); err != nil {
		t.Fatal(err)
	}
	key := newSoftKey(t, origin)

	// Adding a passkey needs the password; the first one brings recovery codes.
	if c, res := e.call(t, "POST", "/api/v1/account/two-step/passkeys/options", map[string]any{"password": "nope nope nope"}); c != 403 {
		t.Fatalf("wrong password: %d %v", c, res)
	}
	reg := e.ceremony(t, "/api/v1/account/two-step/passkeys/options", map[string]any{"password": goodPassword})
	if reg.Options.PublicKey.RP.ID != "localhost" {
		t.Fatalf("rp id: %q", reg.Options.PublicKey.RP.ID)
	}
	if c, res := e.call(t, "POST", "/api/v1/account/two-step/passkeys", map[string]any{"token": reg.Token, "name": " ", "credential": key.create(t, reg)}); c != 400 || res["error"] != "invalid_passkey_name" {
		t.Fatalf("empty name: %d %v", c, res)
	}
	reg = e.ceremony(t, "/api/v1/account/two-step/passkeys/options", map[string]any{"password": goodPassword})
	c, res := e.call(t, "POST", "/api/v1/account/two-step/passkeys", map[string]any{"token": reg.Token, "name": "Laptop", "credential": key.create(t, reg)})
	if c != 201 || len(codes(t, res)) != 10 {
		t.Fatalf("add: %d %v", c, res)
	}
	pk := res["passkey"].(map[string]any)
	if pk["name"] != "Laptop" || pk["synced"] != true {
		t.Fatalf("passkey: %v", pk)
	}
	// The same authenticator can't be added twice: the options exclude it.
	reg = e.ceremony(t, "/api/v1/account/two-step/passkeys/options", map[string]any{"password": goodPassword})
	if c, res := e.call(t, "POST", "/api/v1/account/two-step/passkeys", map[string]any{"token": reg.Token, "name": "Again", "credential": key.create(t, reg)}); c != 401 || res["error"] != "passkey_failed" {
		t.Fatalf("added twice: %d %v", c, res)
	}

	// Second step after the password.
	b := e.fresh()
	token, methods := b.password(t, "alice")
	if len(methods) != 2 || methods[0] != "passkey" {
		t.Fatalf("methods: %v", methods)
	}
	get := b.ceremony(t, "/api/v1/auth/login/passkey/options", map[string]any{"token": token})
	if get.Token != token || len(get.Options.PublicKey.AllowCredentials) != 1 {
		t.Fatalf("options: %+v", get)
	}
	// Someone else's key doesn't do.
	stranger := newSoftKey(t, origin)
	stranger.user = key.user
	if c, res := b.call(t, "POST", "/api/v1/auth/login/passkey", map[string]any{"token": token, "credential": stranger.get(t, get)}); c != 401 || res["error"] != "passkey_failed" {
		t.Fatalf("stranger: %d %v", c, res)
	}
	if c, res := b.call(t, "POST", "/api/v1/auth/login/passkey", map[string]any{"token": token, "credential": key.get(t, get)}); c != 200 || res["username"] != "alice" {
		t.Fatalf("passkey second step: %d %v", c, res)
	}
	if !b.signedIn(t) {
		t.Fatal("not signed in")
	}

	// A passkey alone signs in (the browser picks it; the device checks the user).
	b = e.fresh()
	get = b.ceremony(t, "/api/v1/auth/login/passkey/options", map[string]any{})
	if get.Token == "" || len(get.Options.PublicKey.AllowCredentials) != 0 {
		t.Fatalf("passwordless options: %+v", get)
	}
	if c, res := b.call(t, "POST", "/api/v1/auth/login/passkey", map[string]any{"token": get.Token, "credential": stranger.get(t, get)}); c != 401 {
		t.Fatalf("passwordless stranger: %d %v", c, res)
	}
	get = b.ceremony(t, "/api/v1/auth/login/passkey/options", map[string]any{})
	if c, res := b.call(t, "POST", "/api/v1/auth/login/passkey", map[string]any{"token": get.Token, "credential": key.get(t, get)}); c != 200 || res["username"] != "alice" {
		t.Fatalf("passwordless: %d %v", c, res)
	}
	// An answer works once.
	if c, _ := b.fresh().call(t, "POST", "/api/v1/auth/login/passkey", map[string]any{"token": get.Token, "credential": key.get(t, get)}); c != 401 {
		t.Fatalf("replayed: %d", c)
	}

	_, st := e.call(t, "GET", "/api/v1/account/two-step", nil)
	keys := st["passkeys"].([]any)
	if st["enabled"] != true || len(keys) != 1 || keys[0].(map[string]any)["last_used_at"] == nil {
		t.Fatalf("status: %v", st)
	}
	id := keys[0].(map[string]any)["id"].(string)
	if c, _ := e.call(t, "PATCH", "/api/v1/account/two-step/passkeys/"+id, map[string]any{"name": "Phone"}); c != 204 {
		t.Fatalf("rename: %d", c)
	}
	if c, _ := e.call(t, "DELETE", "/api/v1/account/two-step/passkeys/"+id, map[string]any{"password": "nope nope nope"}); c != 403 {
		t.Fatalf("delete, wrong password: %d", c)
	}
	if c, _ := e.call(t, "DELETE", "/api/v1/account/two-step/passkeys/"+id, map[string]any{"password": goodPassword}); c != 204 {
		t.Fatalf("delete: %d", c)
	}
	if c, res := e.fresh().call(t, "POST", "/api/v1/auth/login", map[string]any{"login": "alice", "password": goodPassword}); c != 200 || res["username"] != "alice" {
		t.Fatalf("login after removing the passkey: %d %v", c, res)
	}

	// The admin CLI's reset turns everything off.
	reg = e.ceremony(t, "/api/v1/account/two-step/passkeys/options", map[string]any{"password": goodPassword})
	e.call(t, "POST", "/api/v1/account/two-step/passkeys", map[string]any{"token": reg.Token, "name": "Key", "credential": newSoftKey(t, origin).create(t, reg)})
	var uid string
	e.db.QueryRow(`SELECT id FROM users WHERE username = 'alice'`).Scan(&uid)
	if on, _ := e.auth.HasTwoStep(context.Background(), uid); !on {
		t.Fatal("not on before reset")
	}
	if err := e.auth.ResetTwoStep(context.Background(), uid); err != nil {
		t.Fatal(err)
	}
	if on, _ := e.auth.HasTwoStep(context.Background(), uid); on {
		t.Fatal("still on after reset")
	}
}
