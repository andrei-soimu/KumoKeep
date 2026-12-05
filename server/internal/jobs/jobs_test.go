package jobs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/db"
)

func newQueue(t *testing.T) (*Queue, *time.Time) {
	t.Helper()
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(ctx, database); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO users (id, username, email, password_hash, role, locale, created_at, updated_at)
		VALUES ('u1', 'u', 'u@example.com', '', 'user', 'en', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	q := New(database, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	q.now = func() time.Time { return now }
	return q, &now
}

func TestRunAndDedupe(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	var ran []string
	q.Handle("k", func(_ context.Context, j Job) error { ran = append(ran, j.Key); return nil })
	q.Enqueue(ctx, "k", "u1", "a")
	q.Enqueue(ctx, "k", "u1", "a") // same job
	q.Enqueue(ctx, "k", "u1", "b")
	if n, _ := q.Pending(ctx, "k", "u1"); n != 2 {
		t.Fatalf("pending %d", n)
	}
	if err := q.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 2 {
		t.Fatalf("ran %v", ran)
	}
	if n, _ := q.Pending(ctx, "k", "u1"); n != 0 {
		t.Fatalf("left %d", n)
	}
}

func TestRetryBackoffAndGiveUp(t *testing.T) {
	q, now := newQueue(t)
	ctx := context.Background()
	calls := 0
	q.Handle("k", func(context.Context, Job) error { calls++; return errors.New("flaky") })
	q.Enqueue(ctx, "k", "u1", "a")
	q.RunDue(ctx)
	if calls != 1 {
		t.Fatalf("calls %d", calls)
	}
	q.RunDue(ctx) // not due yet: backing off
	if calls != 1 {
		t.Fatalf("ran during backoff: %d", calls)
	}
	for i := range MaxAttempts {
		*now = now.Add(maxBackoff)
		q.RunDue(ctx)
		_ = i
	}
	if calls != MaxAttempts {
		t.Fatalf("calls %d, want %d", calls, MaxAttempts)
	}
	if n, _ := q.Pending(ctx, "k", "u1"); n != 0 {
		t.Fatalf("not given up: %d", n)
	}
}

func TestPermanentAndPanic(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	q.Handle("perm", func(context.Context, Job) error { return Permanent(errors.New("broken file")) })
	q.Handle("panic", func(context.Context, Job) error { panic("boom") })
	q.Enqueue(ctx, "perm", "u1", "a")
	q.Enqueue(ctx, "panic", "u1", "b")
	q.Enqueue(ctx, "nobody", "u1", "c") // no handler
	q.RunDue(ctx)
	for _, k := range []string{"perm", "panic", "nobody"} {
		if n, _ := q.Pending(ctx, k, "u1"); n != 0 {
			t.Errorf("%s still queued", k)
		}
	}
}

// Enqueued again while running: it runs once more afterwards.
func TestRequeuedWhileRunning(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	calls := 0
	q.Handle("k", func(ctx context.Context, j Job) error {
		calls++
		if calls == 1 {
			q.Enqueue(ctx, "k", "u1", "a")
		}
		return nil
	})
	q.Enqueue(ctx, "k", "u1", "a")
	q.RunDue(ctx)
	if calls != 2 {
		t.Fatalf("calls %d", calls)
	}
}

func TestWorkers(t *testing.T) {
	q, _ := newQueue(t)
	q.now = time.Now
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 10)
	q.Handle("k", func(_ context.Context, j Job) error { done <- j.Key; return nil })
	go q.Run(ctx, 2)
	for _, k := range []string{"a", "b", "c"} {
		q.Enqueue(ctx, "k", "u1", k)
	}
	got := map[string]bool{}
	for range 3 {
		select {
		case k := <-done:
			got[k] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("only ran %v", got)
		}
	}
}
