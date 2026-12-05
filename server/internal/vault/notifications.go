package vault

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Live notifications: the apps keep a WebSocket open to
// /vault/notifications/hub and sync as soon as the vault changes elsewhere,
// instead of at their next periodic sync. The apps speak ASP.NET Core
// SignalR with its MessagePack protocol, without the negotiate step; the
// server only ever sends "ReceiveMessage" invocations and pings, and ignores
// everything an app sends after the handshake except to know it is there.

// updateType is the kind of change an app is told about; the numbers are
// the apps' own.
type updateType int

const (
	syncCipherUpdate updateType = 0
	syncCipherCreate updateType = 1
	syncLoginDelete  updateType = 2
	syncFolderDelete updateType = 3
	syncCiphers      updateType = 4
	syncVault        updateType = 5
	syncFolderCreate updateType = 7
	syncFolderUpdate updateType = 8
	syncSettings     updateType = 10
	logOut           updateType = 11
)

const (
	hubPingInterval   = 15 * time.Second
	hubClientTimeout  = 30 * time.Second // as ASP.NET Core SignalR: silence this long means the app is gone
	hubHandshakeLimit = 15 * time.Second
	hubMaxPerUser     = 25 // apps and browser tabs signed in at once
	hubQueue          = 32 // messages waiting for a slow connection before it's dropped
	recordSeparator   = 0x1e
)

type hubConn struct {
	userID string
	device string // the server's device id, to sign out one app
	send   chan []byte
	once   sync.Once
	closed chan struct{}
}

func (c *hubConn) close() { c.once.Do(func() { close(c.closed) }) }

// hub holds the open connections, by user.
type hub struct {
	mu    sync.Mutex
	conns map[string]map[*hubConn]struct{}
	shut  bool
}

func newHub() *hub { return &hub{conns: map[string]map[*hubConn]struct{}{}} }

var errHubFull = errors.New("too many connections")

func (h *hub) add(c *hubConn) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shut {
		return http.ErrServerClosed
	}
	m := h.conns[c.userID]
	if len(m) >= hubMaxPerUser {
		return errHubFull
	}
	if m == nil {
		m = map[*hubConn]struct{}{}
		h.conns[c.userID] = m
	}
	m[c] = struct{}{}
	return nil
}

func (h *hub) remove(c *hubConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.conns[c.userID]; m != nil {
		delete(m, c)
		if len(m) == 0 {
			delete(h.conns, c.userID)
		}
	}
}

// send queues msg for the user's connections (one device's, if device is
// set); a connection too far behind is dropped, and its app catches up
// when it reconnects.
func (h *hub) send(userID, device string, msg []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns[userID] {
		if device != "" && c.device != device {
			continue
		}
		select {
		case c.send <- msg:
		default:
			c.close()
		}
	}
}

// disconnect closes the user's connections (one device's, if set), after
// what is already queued.
func (h *hub) disconnect(userID, device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.conns[userID] {
		if device == "" || c.device == device {
			select {
			case c.send <- nil: // nil: close once sent
			default:
				c.close()
			}
		}
	}
}

func (h *hub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shut = true
	for _, m := range h.conns {
		for c := range m {
			c.close()
		}
	}
}

// CloseNotifications ends every live connection, for shutdown: the HTTP
// server doesn't track them once they are WebSockets.
func (s *Service) CloseNotifications() { s.hub.closeAll() }

// handleHub upgrades an app's connection. The access token comes in the
// query string (browsers can't set headers on a WebSocket) or, from the
// native apps, the Authorization header.
func (s *Service) handleHub(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("access_token")
	if token == "" {
		token, _ = strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	au, err := s.checkToken(r.Context(), strings.TrimSpace(token))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c := &hubConn{userID: au.Account.UserID, device: au.Device.ID, send: make(chan []byte, hubQueue), closed: make(chan struct{})}
	if err := s.hub.add(c); errors.Is(err, errHubFull) {
		s.fail(w, r, &apiError{status: http.StatusTooManyRequests, message: "Too many open connections."})
		return
	} else if err != nil {
		s.fail(w, r, &apiError{status: http.StatusServiceUnavailable, message: "The server is shutting down."})
		return
	}
	defer s.hub.remove(c)

	// Any origin: the browser extensions and the desktop app connect from
	// their own, and nothing here rides on cookies (the token is in the URL),
	// so another site can't connect as the user.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(4 << 10)
	s.serveHub(ws, c)
}

func (s *Service) serveHub(ws *websocket.Conn, c *hubConn) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The handshake: the app names its protocol, the server agrees.
	hctx, hcancel := context.WithTimeout(ctx, hubHandshakeLimit)
	_, data, err := ws.Read(hctx)
	hcancel()
	if err != nil {
		return
	}
	var hello struct {
		Protocol string `json:"protocol"`
		Version  int    `json:"version"`
	}
	if json.Unmarshal([]byte(strings.TrimSuffix(string(data), string(rune(recordSeparator)))), &hello) != nil ||
		hello.Protocol != "messagepack" || hello.Version != 1 {
		reply := `{"error":"Only the messagepack protocol, version 1, is supported."}` + string(rune(recordSeparator))
		ws.Write(ctx, websocket.MessageText, []byte(reply))
		ws.Close(websocket.StatusPolicyViolation, "unsupported protocol")
		return
	}
	if ws.Write(ctx, websocket.MessageBinary, []byte{'{', '}', recordSeparator}) != nil {
		return
	}

	// Reads only show the app is still there (its pings, every 15 seconds).
	heard := make(chan struct{}, 1)
	go func() {
		defer cancel()
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
			select {
			case heard <- struct{}{}:
			default:
			}
		}
	}()

	ping := time.NewTicker(hubPingInterval)
	defer ping.Stop()
	last := time.Now()
	write := func(msg []byte) bool {
		wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
		defer wcancel()
		return ws.Write(wctx, websocket.MessageBinary, msg) == nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.closed:
			ws.Close(websocket.StatusGoingAway, "")
			return
		case <-heard:
			last = time.Now()
		case msg := <-c.send:
			if msg == nil {
				ws.Close(websocket.StatusNormalClosure, "")
				return
			}
			if !write(msg) {
				return
			}
		case <-ping.C:
			if time.Since(last) > hubClientTimeout {
				return
			}
			if !write(hubPing) {
				return
			}
		}
	}
}

// What the vault tells the apps. ContextId is the acting app's identifier,
// so it skips its own change; RevisionDate is now, so the others fetch.

func (s *Service) pushCipher(au authed, t updateType, id string) {
	s.push(au.Account.UserID, au.Device.Identifier, t, mp{
		{"Id", id}, {"UserId", au.Account.UserID}, {"OrganizationId", nil}, {"CollectionIds", nil},
		{"RevisionDate", s.now()},
	})
}

func (s *Service) pushFolder(au authed, t updateType, id string) {
	s.push(au.Account.UserID, au.Device.Identifier, t, mp{{"Id", id}, {"UserId", au.Account.UserID}, {"RevisionDate", s.now()}})
}

// pushUser asks for a full sync (syncVault, syncCiphers, syncSettings);
// actingDevice is "" when the change came from the web app.
func (s *Service) pushUser(userID, actingDevice string, t updateType) {
	s.push(userID, actingDevice, t, mp{{"UserId", userID}, {"Date", s.now()}})
}

func (s *Service) push(userID, actingDevice string, t updateType, payload mp) {
	s.hub.send(userID, "", invocation(actingDevice, t, payload))
}

// signOutApps tells the user's apps (one device's, if set) they were
// signed out, then closes their connections.
func (s *Service) signOutApps(userID, device string) {
	s.hub.send(userID, device, invocation("", logOut, mp{{"UserId", userID}, {"Date", s.now()}}))
	s.hub.disconnect(userID, device)
}

// invocation builds a SignalR "ReceiveMessage" invocation:
// [1 (invocation), headers {}, invocation id nil, target, [arguments]].
func invocation(actingDevice string, t updateType, payload mp) []byte {
	var context any
	if actingDevice != "" {
		context = actingDevice
	}
	return frame([]any{1, mp{}, nil, "ReceiveMessage", []any{
		mp{{"ContextId", context}, {"Type", int(t)}, {"Payload", payload}},
	}})
}

// hubPing is SignalR's ping message, [6].
var hubPing = frame([]any{6})

// frame encodes v in MessagePack, after its length as a varint (7 bits a
// byte, low first), as SignalR's binary framing has it.
func frame(v any) []byte {
	body := msgpack(nil, v)
	var out []byte
	n := len(body)
	for {
		b := byte(n & 0x7f)
		n >>= 7
		if n > 0 {
			b |= 0x80
		}
		out = append(out, b)
		if n == 0 {
			break
		}
	}
	return append(out, body...)
}

// mp is a MessagePack map with its keys in order.
type mp []struct {
	k string
	v any
}

// msgpack encodes the few kinds of value the notifications use. Times are
// the timestamp extension (type -1), which the apps read as dates.
func msgpack(b []byte, v any) []byte {
	switch v := v.(type) {
	case nil:
		return append(b, 0xc0)
	case bool:
		if v {
			return append(b, 0xc3)
		}
		return append(b, 0xc2)
	case int:
		switch {
		case v >= 0 && v < 128:
			return append(b, byte(v))
		case v >= -32 && v < 0:
			return append(b, byte(v))
		default:
			return binary.BigEndian.AppendUint64(append(b, 0xd3), uint64(v))
		}
	case string:
		switch n := len(v); {
		case n < 32:
			b = append(b, 0xa0|byte(n))
		case n < 1<<8:
			b = append(b, 0xd9, byte(n))
		case n < 1<<16:
			b = binary.BigEndian.AppendUint16(append(b, 0xda), uint16(n))
		default:
			b = binary.BigEndian.AppendUint32(append(b, 0xdb), uint32(n))
		}
		return append(b, v...)
	case []any:
		b = arrayHeader(b, len(v), 0x90, 0xdc)
		for _, x := range v {
			b = msgpack(b, x)
		}
		return b
	case mp:
		b = arrayHeader(b, len(v), 0x80, 0xde)
		for _, kv := range v {
			b = msgpack(msgpack(b, kv.k), kv.v)
		}
		return b
	case time.Time:
		// timestamp 64: nanoseconds in the top 30 bits, seconds in the low 34.
		ts := uint64(v.Nanosecond())<<34 | uint64(v.Unix())
		return binary.BigEndian.AppendUint64(append(b, 0xd7, 0xff), ts)
	}
	panic("msgpack: unsupported value")
}

func arrayHeader(b []byte, n int, fix, b16 byte) []byte {
	if n < 16 {
		return append(b, fix|byte(n))
	}
	return binary.BigEndian.AppendUint16(append(b, b16), uint16(n))
}
