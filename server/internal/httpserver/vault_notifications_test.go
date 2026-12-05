package httpserver

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/andrei-soimu/KumoKeep/server/internal/vault/vaulttest"
)

// hubClient is an app's side of the notifications hub, as the apps'
// SignalR client does it: no negotiate, MessagePack protocol.
type hubClient struct {
	t  *testing.T
	ws *websocket.Conn
}

func (e *testEnv) dialHub(t *testing.T, access string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	u := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/vault/notifications/hub?access_token=" + access
	return websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"chrome-extension://abc"}}})
}

func (e *testEnv) openHub(t *testing.T, access string) *hubClient {
	t.Helper()
	ws, _, err := e.dialHub(t, access)
	if err != nil {
		t.Fatalf("dial hub: %v", err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	h := &hubClient{t: t, ws: ws}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte("{\"protocol\":\"messagepack\",\"version\":1}\x1e")); err != nil {
		t.Fatal(err)
	}
	if _, data, err := ws.Read(ctx); err != nil || string(data) != "{}\x1e" {
		t.Fatalf("handshake reply: %q %v", data, err)
	}
	return h
}

// next reads the next invocation (skipping pings) and returns its argument.
func (h *hubClient) next() map[string]any {
	h.t.Helper()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, data, err := h.ws.Read(ctx)
		cancel()
		if err != nil {
			h.t.Fatalf("read: %v", err)
		}
		msg := decodeFrame(h.t, data).([]any)
		if msg[0] == int64(6) {
			continue
		}
		if msg[0] != int64(1) || msg[2] != nil || msg[3] != "ReceiveMessage" {
			h.t.Fatalf("not an invocation: %v", msg)
		}
		return msg[4].([]any)[0].(map[string]any)
	}
}

// decodeFrame reads SignalR's varint length prefix and one MessagePack value.
func decodeFrame(t *testing.T, b []byte) any {
	t.Helper()
	n, k := binary.Uvarint(b)
	if k <= 0 || int(n) != len(b)-k {
		t.Fatalf("frame length %d, have %d", n, len(b)-k)
	}
	v, rest, err := unpack(b[k:])
	if err != nil || len(rest) != 0 {
		t.Fatalf("msgpack: %v, %d bytes left", err, len(rest))
	}
	return v
}

// unpack decodes the MessagePack the hub sends (written from the spec, not
// from the server's encoder).
func unpack(b []byte) (any, []byte, error) {
	if len(b) == 0 {
		return nil, nil, errors.New("short")
	}
	c, b := b[0], b[1:]
	str := func(n int, b []byte) (any, []byte, error) {
		if len(b) < n {
			return nil, nil, errors.New("short string")
		}
		return string(b[:n]), b[n:], nil
	}
	seq := func(n int, b []byte, isMap bool) (any, []byte, error) {
		var arr []any
		m := map[string]any{}
		for i := 0; i < n; i++ {
			var v any
			var err error
			if isMap {
				var k any
				if k, b, err = unpack(b); err != nil {
					return nil, nil, err
				}
				if v, b, err = unpack(b); err != nil {
					return nil, nil, err
				}
				m[k.(string)] = v
				continue
			}
			if v, b, err = unpack(b); err != nil {
				return nil, nil, err
			}
			arr = append(arr, v)
		}
		if isMap {
			return m, b, nil
		}
		return arr, b, nil
	}
	switch {
	case c <= 0x7f:
		return int64(c), b, nil
	case c >= 0xe0:
		return int64(int8(c)), b, nil
	case c&0xe0 == 0xa0:
		return str(int(c&0x1f), b)
	case c&0xf0 == 0x90:
		return seq(int(c&0x0f), b, false)
	case c&0xf0 == 0x80:
		return seq(int(c&0x0f), b, true)
	}
	switch c {
	case 0xc0:
		return nil, b, nil
	case 0xc2, 0xc3:
		return c == 0xc3, b, nil
	case 0xd9:
		return str(int(b[0]), b[1:])
	case 0xda:
		return str(int(binary.BigEndian.Uint16(b)), b[2:])
	case 0xdc:
		return seq(int(binary.BigEndian.Uint16(b)), b[2:], false)
	case 0xde:
		return seq(int(binary.BigEndian.Uint16(b)), b[2:], true)
	case 0xd3:
		return int64(binary.BigEndian.Uint64(b)), b[8:], nil
	case 0xd7: // fixext 8
		if int8(b[0]) != -1 {
			return nil, nil, fmt.Errorf("ext type %d", int8(b[0]))
		}
		ts := binary.BigEndian.Uint64(b[1:9])
		return time.Unix(int64(ts&(1<<34-1)), int64(ts>>34)), b[9:], nil
	}
	return nil, nil, fmt.Errorf("unexpected byte %#x", c)
}

// TestVaultNotifications has one app change the vault while another
// listens on the hub, then the web app signs the listener out.
func TestVaultNotifications(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	a := vaulttest.NewAccount("alice@example.com", "correct horse battery staple", vaultIterations)
	e.do(t, "POST", "/api/v1/vault/registration", "", nil)
	if r := e.registerVault(t, a); r.StatusCode != 200 {
		t.Fatalf("register: %d", r.StatusCode)
	}
	_, tok := e.vaultToken(t, login(a, a.PasswordHash))
	actor := tok["access_token"].(string)
	form := login(a, a.PasswordHash)
	form.Set("deviceIdentifier", "dev-2")
	form.Set("deviceType", "2")
	_, tok = e.vaultToken(t, form)
	listener := tok["access_token"].(string)

	// No token, no connection.
	if _, r, err := e.dialHub(t, "nope"); err == nil || r == nil || r.StatusCode != 401 {
		t.Fatalf("hub with a bad token: %v %v", r, err)
	}
	// Only the MessagePack protocol.
	ws, _, err := e.dialHub(t, actor)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws.Write(ctx, websocket.MessageText, []byte("{\"protocol\":\"json\",\"version\":1}\x1e"))
	if _, data, err := ws.Read(ctx); err != nil || !strings.Contains(string(data), `"error"`) {
		t.Fatalf("json protocol: %q %v", data, err)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("json protocol not closed: %v", err)
	}

	h := e.openHub(t, listener)
	payload, _ := base64.RawURLEncoding.DecodeString(strings.Split(listener, ".")[1])
	var claims struct{ Sub, Device string }
	json.Unmarshal(payload, &claims)

	check := func(what string, m map[string]any, typ int64, id string) {
		t.Helper()
		p := m["Payload"].(map[string]any)
		if m["Type"] != typ || m["ContextId"] != "dev-1" || p["UserId"] != claims.Sub || (id != "" && p["Id"] != id) {
			t.Fatalf("%s: %v", what, m)
		}
		if d, ok := p["RevisionDate"].(time.Time); !ok || time.Since(d).Abs() > time.Minute {
			t.Fatalf("%s: revision date %v", what, p["RevisionDate"])
		}
	}

	_, item := e.vaultJSON(t, "POST", "/api/ciphers", map[string]any{
		"type": 2, "name": vaulttest.EncryptString(a.UserKey, "Note"), "secureNote": map[string]any{"type": 0},
	}, actor)
	id := item["id"].(string)
	check("create", h.next(), 1, id)

	_, item = e.vaultJSON(t, "PUT", "/api/ciphers/"+id, map[string]any{
		"type": 2, "name": vaulttest.EncryptString(a.UserKey, "Renamed"), "secureNote": map[string]any{"type": 0},
	}, actor)
	check("update", h.next(), 0, id)

	_, folder := e.vaultJSON(t, "POST", "/api/folders", map[string]any{"name": vaulttest.EncryptString(a.UserKey, "Work")}, actor)
	check("folder", h.next(), 7, folder["id"].(string))

	e.vaultJSON(t, "PUT", "/api/ciphers/move", map[string]any{"ids": []string{id}, "folderId": folder["id"]}, actor)
	check("move", h.next(), 0, id)

	e.vaultJSON(t, "DELETE", "/api/folders/"+folder["id"].(string), nil, actor)
	check("folder delete", h.next(), 3, folder["id"].(string))

	e.vaultJSON(t, "DELETE", "/api/ciphers/"+id, nil, actor)
	check("delete", h.next(), 2, id)

	e.vaultJSON(t, "POST", "/api/ciphers/import", map[string]any{"ciphers": []any{}, "folders": []any{}}, actor)
	if m := h.next(); m["Type"] != int64(5) || m["Payload"].(map[string]any)["UserId"] != claims.Sub {
		t.Fatalf("import: %v", m)
	}

	// Signing the listening app out from the web app tells it, then hangs up.
	if r := e.do(t, "DELETE", "/api/v1/vault/devices/"+claims.Device, "", nil); r.StatusCode != 204 {
		t.Fatalf("sign out: %d", r.StatusCode)
	}
	if m := h.next(); m["Type"] != int64(11) || m["ContextId"] != nil {
		t.Fatalf("logout: %v", m)
	}
	if _, _, err := h.ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatalf("not closed after logout: %v", err)
	}
	if _, r, err := e.dialHub(t, listener); err == nil || r.StatusCode != 401 {
		t.Fatalf("signed-out app reconnects: %v", err)
	}

	// Shutting down closes the connections still open, and refuses new ones.
	h = e.openHub(t, actor)
	e.vault.CloseNotifications()
	if _, _, err := h.ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("not closed at shutdown: %v", err)
	}
	if _, r, err := e.dialHub(t, actor); err == nil || r.StatusCode != 503 {
		t.Fatalf("connected after shutdown: %v", err)
	}
}
