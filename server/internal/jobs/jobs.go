// Package jobs is a small background job queue stored in SQLite.
//
// A job is a kind plus a key (what it is about, such as a node id): at most
// one job per kind and key waits at a time, and enqueueing it again only
// makes it due now. Workers claim due jobs with a lease, so a crashed
// server's jobs run again after restart. Handlers must be idempotent. A
// failed job is retried with exponential backoff, then dropped (and logged).
package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

const (
	// lease is how long a worker owns a job before others may take it.
	lease = 10 * time.Minute
	// MaxAttempts before a job is dropped.
	MaxAttempts = 6
	baseBackoff = 30 * time.Second
	maxBackoff  = 6 * time.Hour
	idlePoll    = 30 * time.Second
)

// Job is one unit of work.
type Job struct {
	ID       int64
	Kind     string
	UserID   string
	Key      string
	Attempts int // failed attempts so far
	gen      int64
}

// Handler does a job. Returning Permanent(err) drops the job without retrying.
type Handler func(ctx context.Context, j Job) error

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// Permanent marks an error that retrying can't fix.
func Permanent(err error) error { return permanentError{err} }

type Queue struct {
	db  *sql.DB
	log *slog.Logger
	now func() time.Time

	mu       sync.Mutex
	handlers map[string]Handler
	wake     chan struct{}
}

func New(db *sql.DB, log *slog.Logger) *Queue {
	return &Queue{db: db, log: log, now: time.Now, handlers: map[string]Handler{}, wake: make(chan struct{}, 1)}
}

// Handle registers the handler for a kind. Call before Run.
func (q *Queue) Handle(kind string, h Handler) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.handlers[kind] = h
}

// Enqueue adds a job, or makes the waiting one for this kind and key due now.
func (q *Queue) Enqueue(ctx context.Context, kind, userID, key string) error {
	now := q.now().UnixMilli()
	_, err := q.db.ExecContext(ctx, `
		INSERT INTO jobs (kind, user_id, key, run_at, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (kind, key) DO UPDATE SET run_at = excluded.run_at, attempts = 0, last_error = '', gen = gen + 1`,
		kind, userID, key, now, now)
	if err == nil {
		q.poke()
	}
	return err
}

// Cancel drops the waiting job for a kind and key, if any. A job already
// running finishes.
func (q *Queue) Cancel(ctx context.Context, kind, key string) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM jobs WHERE kind = ? AND key = ? AND (locked_until IS NULL OR locked_until < ?)`,
		kind, key, q.now().UnixMilli())
	return err
}

func (q *Queue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Pending counts jobs of a kind waiting or running for a user.
func (q *Queue) Pending(ctx context.Context, kind, userID string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND user_id = ?`, kind, userID).Scan(&n)
	return n, err
}

// Run starts workers and blocks until ctx ends.
func (q *Queue) Run(ctx context.Context, workers int) {
	var wg sync.WaitGroup
	for range max(1, workers) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q.work(ctx)
		}()
	}
	wg.Wait()
}

func (q *Queue) work(ctx context.Context) {
	for ctx.Err() == nil {
		j, ok, err := q.claim(ctx)
		if err != nil {
			if ctx.Err() == nil {
				q.log.Error("jobs: claim failed", "err", err)
			}
			ok = false
		}
		if ok {
			q.run(ctx, j)
			continue
		}
		t := time.NewTimer(idlePoll)
		select {
		case <-ctx.Done():
		case <-q.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// RunDue runs every due job in this goroutine, for tests and tools.
func (q *Queue) RunDue(ctx context.Context) error {
	for {
		j, ok, err := q.claim(ctx)
		if err != nil || !ok {
			return err
		}
		q.run(ctx, j)
	}
}

// claim takes the next due job and leases it.
func (q *Queue) claim(ctx context.Context) (Job, bool, error) {
	now := q.now().UnixMilli()
	var j Job
	err := q.db.QueryRowContext(ctx, `
		UPDATE jobs SET locked_until = ?
		WHERE id = (
			SELECT id FROM jobs
			WHERE run_at <= ? AND (locked_until IS NULL OR locked_until < ?)
			ORDER BY run_at, id LIMIT 1
		)
		RETURNING id, kind, user_id, key, attempts, gen`,
		now+lease.Milliseconds(), now, now).Scan(&j.ID, &j.Kind, &j.UserID, &j.Key, &j.Attempts, &j.gen)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	return j, err == nil, err
}

func (q *Queue) run(ctx context.Context, j Job) {
	q.mu.Lock()
	h := q.handlers[j.Kind]
	q.mu.Unlock()
	var err error
	if h == nil {
		err = Permanent(fmt.Errorf("no handler for job kind %q", j.Kind))
	} else {
		err = safely(ctx, h, j)
	}
	if ctx.Err() != nil {
		return // shutting down: the lease runs out and it runs again
	}
	bg := context.WithoutCancel(ctx)
	if err == nil {
		// Done, unless it was enqueued again meanwhile: then it runs again.
		res, err := q.db.ExecContext(bg, `DELETE FROM jobs WHERE id = ? AND gen = ?`, j.ID, j.gen)
		if err != nil {
			q.log.Error("jobs: can't remove a finished job", "kind", j.Kind, "err", err)
		} else if n, _ := res.RowsAffected(); n == 0 {
			q.db.ExecContext(bg, `UPDATE jobs SET locked_until = NULL WHERE id = ?`, j.ID)
			q.poke()
		}
		return
	}
	attempts := j.Attempts + 1
	var perm permanentError
	if errors.As(err, &perm) || attempts >= MaxAttempts {
		q.log.Warn("jobs: giving up", "kind", j.Kind, "key", j.Key, "attempts", attempts, "err", err)
		q.db.ExecContext(bg, `DELETE FROM jobs WHERE id = ? AND gen = ?`, j.ID, j.gen)
		q.db.ExecContext(bg, `UPDATE jobs SET locked_until = NULL WHERE id = ?`, j.ID) // enqueued again meanwhile
		return
	}
	backoff := min(baseBackoff<<(attempts-1), maxBackoff)
	q.log.Info("jobs: will retry", "kind", j.Kind, "key", j.Key, "attempts", attempts, "in", backoff, "err", err)
	// Enqueued again meanwhile: leave it due now instead.
	_, dbErr := q.db.ExecContext(bg,
		`UPDATE jobs SET attempts = ?, last_error = ?, run_at = ?, locked_until = NULL WHERE id = ? AND gen = ?`,
		attempts, err.Error(), q.now().Add(backoff).UnixMilli(), j.ID, j.gen)
	q.db.ExecContext(bg, `UPDATE jobs SET locked_until = NULL WHERE id = ?`, j.ID)
	if dbErr != nil {
		q.log.Error("jobs: can't reschedule", "kind", j.Kind, "err", dbErr)
	}
}

// safely runs a handler, turning a panic into a permanent error: handlers
// parse untrusted files.
func safely(ctx context.Context, h Handler, j Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = Permanent(fmt.Errorf("panic: %v\n%s", r, debug.Stack()))
		}
	}()
	return h(ctx, j)
}
