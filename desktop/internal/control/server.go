package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// maxLine bounds one request; requests are small.
const maxLine = 1 << 20

const writeTimeout = 5 * time.Second

// maxSocketPath is the longest Unix socket path Linux accepts.
const maxSocketPath = 107

// Handler answers one request. Errors that aren't *Error are sent as
// CodeInternal.
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// Server serves the control socket.
type Server struct {
	handle Handler
	// OnSubscribe is called after a client subscribed; the daemon then
	// broadcasts its status. All events come from Broadcast, so they
	// arrive in order.
	OnSubscribe func()

	mu   sync.Mutex
	subs map[*conn]struct{}
}

func NewServer(h Handler) *Server {
	return &Server{handle: h, subs: map[*conn]struct{}{}}
}

// Listen creates the socket, replacing a stale one. The caller must hold
// the daemon lock, so no live daemon owns the old socket.
func Listen(path string) (net.Listener, error) {
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("control socket path too long (%d bytes, the limit is %d): %s; set XDG_RUNTIME_DIR to a shorter folder", len(path), maxSocketPath, path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old := unix.Umask(0o177) // the socket is created 0600
	ln, err := net.Listen("unix", path)
	unix.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// Serve accepts connections until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		nc, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		uc, ok := nc.(*net.UnixConn)
		if !ok || !sameUser(uc) {
			nc.Close()
			continue
		}
		c := &conn{nc: uc}
		go s.serveConn(ctx, c)
	}
}

// sameUser checks the peer's uid: the socket's mode already limits access,
// this guards against a looser umask or directory mode.
func sameUser(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return false
	}
	return int(cred.Uid) == os.Getuid()
}

type conn struct {
	nc *net.UnixConn
	mu sync.Mutex // serialises writes
}

func (c *conn) send(r Response) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nc.SetWriteDeadline(time.Now().Add(writeTimeout)) // a stuck client is dropped
	_, err = c.nc.Write(append(b, '\n'))
	return err
}

func (s *Server) serveConn(ctx context.Context, c *conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.subs, c)
		s.mu.Unlock()
		c.nc.Close()
	}()
	sc := bufio.NewScanner(c.nc)
	sc.Buffer(make([]byte, 4096), maxLine)
	for sc.Scan() {
		var req Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			c.send(Response{Error: &Error{Code: CodeBadRequest, Message: err.Error()}})
			return
		}
		// Requests run concurrently: sync and login can take a while.
		go s.serveRequest(ctx, c, req)
	}
}

func (s *Server) serveRequest(ctx context.Context, c *conn, req Request) {
	if req.Method == MethodSubscribe {
		s.mu.Lock()
		s.subs[c] = struct{}{}
		s.mu.Unlock()
		c.send(Response{ID: req.ID, Result: json.RawMessage("{}")})
		if s.OnSubscribe != nil {
			s.OnSubscribe()
		}
		return
	}
	res, err := s.handle(ctx, req.Method, req.Params)
	resp := Response{ID: req.ID}
	if err == nil {
		resp.Result, err = json.Marshal(res)
	}
	if err != nil {
		var ce *Error
		if !errors.As(err, &ce) {
			ce = &Error{Code: CodeInternal, Message: err.Error()}
		}
		resp.Result, resp.Error = nil, ce
	}
	c.send(resp)
}

// Broadcast sends a status event to every subscriber.
func (s *Server) Broadcast(st Status) {
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	s.mu.Lock()
	subs := make([]*conn, 0, len(s.subs))
	for c := range s.subs {
		subs = append(subs, c)
	}
	s.mu.Unlock()
	for _, c := range subs {
		if c.send(Response{Event: EventStatus, Result: b}) != nil {
			c.nc.Close()
		}
	}
}
