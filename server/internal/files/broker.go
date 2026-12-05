package files

import "sync"

// Broker tells connected clients (via /api/v1/sync/events) that a user's
// files changed. It carries only the new cursor; clients fetch the details
// from Changes. Slow listeners never block writers: each has a one-slot
// buffer that always holds the latest cursor.
type Broker struct {
	mu        sync.Mutex
	subs      map[string]map[chan int64]struct{}
	listeners []func(userID string)
	closed    bool
}

// Listen calls fn (in its own goroutine) after every change to any user's
// files, for server-side features that follow them (the photo index).
func (b *Broker) Listen(fn func(userID string)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.listeners = append(b.listeners, fn)
}

func NewBroker() *Broker {
	return &Broker{subs: map[string]map[chan int64]struct{}{}}
}

// Subscribe returns a channel receiving the user's latest cursor after each
// change. It is closed when the broker shuts down. Call cancel when done.
func (b *Broker) Subscribe(userID string) (<-chan int64, func()) {
	ch := make(chan int64, 1)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		close(ch)
		return ch, func() {}
	}
	if b.subs[userID] == nil {
		b.subs[userID] = map[chan int64]struct{}{}
	}
	b.subs[userID][ch] = struct{}{}
	return ch, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[userID][ch]; ok {
			delete(b.subs[userID], ch)
			close(ch)
		}
	}
}

// Publish notifies the user's listeners of a new cursor.
func (b *Broker) Publish(userID string, cursor int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, fn := range b.listeners {
		go fn(userID)
	}
	for ch := range b.subs[userID] {
		select {
		case <-ch: // drop the stale cursor
		default:
		}
		ch <- cursor
	}
}

// Close disconnects all listeners, e.g. on server shutdown, so open event
// streams don't hold up a graceful shutdown.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for _, chans := range b.subs {
		for ch := range chans {
			close(ch)
		}
	}
	b.subs = map[string]map[chan int64]struct{}{}
}
