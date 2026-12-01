package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
)

// ErrClosed means the connection to the daemon ended.
var ErrClosed = errors.New("connection to kumokeep-sync closed")

// Client is a connection to the daemon. It is safe for concurrent use.
type Client struct {
	nc net.Conn

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan Response
	closed  bool
	events  chan Status
	done    chan struct{}
}

// Dial connects to the daemon's socket. It fails right away when no daemon
// is running.
func Dial(ctx context.Context, path string) (*Client, error) {
	var d net.Dialer
	nc, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	c := &Client{nc: nc, pending: map[int64]chan Response{}, events: make(chan Status, 1), done: make(chan struct{})}
	go c.read()
	return c, nil
}

func (c *Client) Close() error { return c.nc.Close() }

// Done is closed when the connection ends.
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) read() {
	defer func() {
		c.mu.Lock()
		c.closed = true
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.events)
		close(c.done)
	}()
	sc := bufio.NewScanner(c.nc)
	sc.Buffer(make([]byte, 64<<10), 64<<20) // a status can list many conflicts
	for sc.Scan() {
		var r Response
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return
		}
		if r.Event == EventStatus {
			var st Status
			if json.Unmarshal(r.Result, &st) != nil {
				continue
			}
			// Keep only the newest status for a slow reader.
			select {
			case <-c.events:
			default:
			}
			c.events <- st
			continue
		}
		c.mu.Lock()
		ch := c.pending[r.ID]
		delete(c.pending, r.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- r
		}
	}
}

// Call sends a request and decodes the result into out (if not nil).
// Errors from the daemon are *Error.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	req := Request{Method: method}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		req.Params = b
	}
	ch := make(chan Response, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.nextID++
	req.ID = c.nextID
	c.pending[req.ID] = ch
	c.mu.Unlock()

	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if _, err := c.nc.Write(append(b, '\n')); err != nil {
		return ErrClosed
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, req.ID)
		c.mu.Unlock()
		return ctx.Err()
	case r, ok := <-ch:
		if !ok {
			return ErrClosed
		}
		if r.Error != nil {
			return r.Error
		}
		if out != nil {
			return json.Unmarshal(r.Result, out)
		}
		return nil
	}
}

// Subscribe asks for status events. The channel gets the current status
// right away, then every change (a slow reader only misses intermediate
// ones); it is closed when the connection ends.
func (c *Client) Subscribe(ctx context.Context) (<-chan Status, error) {
	if err := c.Call(ctx, MethodSubscribe, nil, nil); err != nil {
		return nil, err
	}
	return c.events, nil
}
