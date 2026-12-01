// Package state is the sync client's local database ($XDG_STATE_HOME/kumokeep/sync.db).
//
// It holds:
//   - remote: a mirror of the account's server tree, kept current with the
//     sync API (snapshot once, then the changes feed from a cursor);
//   - base: per folder pair, each item's state at its last successful sync,
//     the "common ancestor" in the three-way comparison;
//   - conflicts and per-pair status, for the CLI and the desktop app.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	db *sql.DB
}

var migrations = []string{
	`CREATE TABLE meta (
		key   TEXT NOT NULL PRIMARY KEY,
		value TEXT NOT NULL
	) STRICT;

	CREATE TABLE remote (
		id        TEXT    NOT NULL PRIMARY KEY,
		parent_id TEXT,              -- NULL for the account's root
		name      TEXT    NOT NULL,
		kind      TEXT    NOT NULL,
		size      INTEGER NOT NULL,
		sha256    TEXT    NOT NULL,  -- hex; '' for folders
		mtime_ms  INTEGER NOT NULL,
		version   INTEGER NOT NULL
	) STRICT;
	CREATE INDEX remote_parent ON remote (parent_id);

	CREATE TABLE base (
		pair     TEXT    NOT NULL,
		path     TEXT    NOT NULL,   -- relative to the pair, '/'-separated, NFC
		kind     TEXT    NOT NULL,
		size     INTEGER NOT NULL,
		mtime_ns INTEGER NOT NULL,   -- local mtime when last synced
		sha256   TEXT    NOT NULL,
		node_id  TEXT    NOT NULL,
		version  INTEGER NOT NULL,
		PRIMARY KEY (pair, path)
	) STRICT;

	CREATE TABLE conflicts (
		pair          TEXT    NOT NULL,
		path          TEXT    NOT NULL,  -- the file that kept the name (server version)
		conflict_path TEXT    NOT NULL,  -- the renamed local version
		created_at    INTEGER NOT NULL,
		PRIMARY KEY (pair, conflict_path)
	) STRICT;

	CREATE TABLE pair_status (
		pair           TEXT    NOT NULL PRIMARY KEY,
		last_sync_at   INTEGER NOT NULL DEFAULT 0,
		error          TEXT    NOT NULL DEFAULT '',
		held_local     INTEGER NOT NULL DEFAULT 0, -- deletions waiting for approval
		held_remote    INTEGER NOT NULL DEFAULT 0,
		allow_deletes  INTEGER NOT NULL DEFAULT 0  -- approval for the next pass
	) STRICT;`,
}

// Open opens (and migrates) the state database.
func Open(ctx context.Context, path string) (*DB, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; the daemon is the only heavy user
	var v int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		db.Close()
		return nil, err
	}
	for i := v; i < len(migrations); i++ {
		if _, err := db.ExecContext(ctx, migrations[i]+fmt.Sprintf(";PRAGMA user_version = %d", i+1)); err != nil {
			db.Close()
			return nil, fmt.Errorf("state migration %d: %w", i+1, err)
		}
	}
	return &DB{db: db}, nil
}

func (d *DB) Close() error { return d.db.Close() }

// --- meta ---

func (d *DB) get(ctx context.Context, key string) (string, error) {
	var v string
	err := d.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (d *DB) set(ctx context.Context, q execer, key, value string) error {
	_, err := q.ExecContext(ctx, "INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value", key, value)
	return err
}

// Cursor returns the remote mirror's journal position; ok is false if the
// mirror hasn't been filled yet (or was reset).
func (d *DB) Cursor(ctx context.Context) (cursor int64, ok bool, err error) {
	v, err := d.get(ctx, "cursor")
	if err != nil || v == "" {
		return 0, false, err
	}
	c, err := strconv.ParseInt(v, 10, 64)
	return c, err == nil, err
}

// Account returns the server and user the state belongs to.
func (d *DB) Account(ctx context.Context) (string, error) { return d.get(ctx, "account") }

// ResetForAccount clears everything if the state belongs to another account,
// so signing in as someone else never mixes sync states.
func (d *DB) ResetForAccount(ctx context.Context, account string) error {
	cur, err := d.Account(ctx)
	if err != nil || cur == account {
		return err
	}
	return d.tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"meta", "remote", "base", "conflicts", "pair_status"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
				return err
			}
		}
		return d.set(ctx, tx, "account", account)
	})
}

// --- remote mirror ---

// Node is a server file or folder as mirrored locally.
type Node struct {
	ID       string
	ParentID string // "" for the root
	Name     string
	Kind     string
	Size     int64
	SHA256   string
	MtimeMs  int64
	Version  int64
}

func (n Node) IsDir() bool { return n.Kind == "dir" }

// RemoteNodes loads the whole mirror.
func (d *DB) RemoteNodes(ctx context.Context) (map[string]Node, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT id, COALESCE(parent_id, ''), name, kind, size, sha256, mtime_ms, version FROM remote")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Node{}
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.ParentID, &n.Name, &n.Kind, &n.Size, &n.SHA256, &n.MtimeMs, &n.Version); err != nil {
			return nil, err
		}
		out[n.ID] = n
	}
	return out, rows.Err()
}

// RemoteUpdate is one batch of mirror changes, applied atomically together
// with the new cursor.
type RemoteUpdate struct {
	Reset   bool // drop the whole mirror first (new snapshot)
	Upserts []Node
	Deletes []string // node ids; their descendants are removed too
	Cursor  int64
}

func (d *DB) ApplyRemote(ctx context.Context, u RemoteUpdate) error {
	return d.tx(ctx, func(tx *sql.Tx) error {
		if u.Reset {
			if _, err := tx.ExecContext(ctx, "DELETE FROM remote"); err != nil {
				return err
			}
		}
		for _, id := range u.Deletes {
			if _, err := tx.ExecContext(ctx, `
				WITH RECURSIVE sub(id) AS (
					SELECT ? UNION ALL SELECT r.id FROM remote r JOIN sub ON r.parent_id = sub.id
				)
				DELETE FROM remote WHERE id IN (SELECT id FROM sub)`, id); err != nil {
				return err
			}
		}
		for _, n := range u.Upserts {
			var parent any
			if n.ParentID != "" {
				parent = n.ParentID
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO remote (id, parent_id, name, kind, size, sha256, mtime_ms, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET parent_id = excluded.parent_id, name = excluded.name, kind = excluded.kind,
					size = excluded.size, sha256 = excluded.sha256, mtime_ms = excluded.mtime_ms, version = excluded.version`,
				n.ID, parent, n.Name, n.Kind, n.Size, n.SHA256, n.MtimeMs, n.Version); err != nil {
				return err
			}
		}
		return d.set(ctx, tx, "cursor", strconv.FormatInt(u.Cursor, 10))
	})
}

// --- base ---

// Entry is an item's state when it was last in sync on both sides.
type Entry struct {
	Path    string
	Kind    string
	Size    int64
	MtimeNs int64
	SHA256  string
	NodeID  string
	Version int64
}

func (e Entry) IsDir() bool { return e.Kind == "dir" }

func (d *DB) Base(ctx context.Context, pair string) (map[string]Entry, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT path, kind, size, mtime_ns, sha256, node_id, version FROM base WHERE pair = ?", pair)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Path, &e.Kind, &e.Size, &e.MtimeNs, &e.SHA256, &e.NodeID, &e.Version); err != nil {
			return nil, err
		}
		out[e.Path] = e
	}
	return out, rows.Err()
}

func (d *DB) PutBase(ctx context.Context, pair string, e Entry) error {
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO base (pair, path, kind, size, mtime_ns, sha256, node_id, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (pair, path) DO UPDATE SET kind = excluded.kind, size = excluded.size, mtime_ns = excluded.mtime_ns,
			sha256 = excluded.sha256, node_id = excluded.node_id, version = excluded.version`,
		pair, e.Path, e.Kind, e.Size, e.MtimeNs, e.SHA256, e.NodeID, e.Version)
	return err
}

// DeleteBase removes an entry and, for a folder, everything under it.
func (d *DB) DeleteBase(ctx context.Context, pair, path string) error {
	// Byte-wise range for "path/…": '0' is the byte after '/'.
	_, err := d.db.ExecContext(ctx, "DELETE FROM base WHERE pair = ? AND (path = ? OR (path > ? AND path < ?))",
		pair, path, path+"/", path+"0")
	return err
}

// --- conflicts ---

type Conflict struct {
	Pair, Path, ConflictPath string
	CreatedAt                time.Time
}

func (d *DB) AddConflict(ctx context.Context, c Conflict) error {
	_, err := d.db.ExecContext(ctx, "INSERT OR REPLACE INTO conflicts (pair, path, conflict_path, created_at) VALUES (?, ?, ?, ?)",
		c.Pair, c.Path, c.ConflictPath, c.CreatedAt.Unix())
	return err
}

func (d *DB) RemoveConflict(ctx context.Context, pair, conflictPath string) error {
	_, err := d.db.ExecContext(ctx, "DELETE FROM conflicts WHERE pair = ? AND conflict_path = ?", pair, conflictPath)
	return err
}

func (d *DB) Conflicts(ctx context.Context, pair string) ([]Conflict, error) {
	q := "SELECT pair, path, conflict_path, created_at FROM conflicts"
	args := []any{}
	if pair != "" {
		q += " WHERE pair = ?"
		args = append(args, pair)
	}
	rows, err := d.db.QueryContext(ctx, q+" ORDER BY created_at DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		var at int64
		if err := rows.Scan(&c.Pair, &c.Path, &c.ConflictPath, &at); err != nil {
			return nil, err
		}
		c.CreatedAt = time.Unix(at, 0)
		out = append(out, c)
	}
	return out, rows.Err()
}

// --- pair status ---

type PairStatus struct {
	Pair       string
	LastSyncAt time.Time // zero if never
	Error      string
	// HeldLocal/HeldRemote are deletions the mass-delete guard is holding
	// back (local = files that would be deleted on this computer).
	HeldLocal, HeldRemote int
	AllowDeletes          bool
}

func (d *DB) Status(ctx context.Context, pair string) (PairStatus, error) {
	s := PairStatus{Pair: pair}
	var at int64
	err := d.db.QueryRowContext(ctx, "SELECT last_sync_at, error, held_local, held_remote, allow_deletes FROM pair_status WHERE pair = ?", pair).
		Scan(&at, &s.Error, &s.HeldLocal, &s.HeldRemote, &s.AllowDeletes)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if at > 0 {
		s.LastSyncAt = time.Unix(at, 0)
	}
	return s, err
}

func (d *DB) PutStatus(ctx context.Context, s PairStatus) error {
	var at int64
	if !s.LastSyncAt.IsZero() {
		at = s.LastSyncAt.Unix()
	}
	_, err := d.db.ExecContext(ctx, `
		INSERT INTO pair_status (pair, last_sync_at, error, held_local, held_remote, allow_deletes) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (pair) DO UPDATE SET last_sync_at = excluded.last_sync_at, error = excluded.error,
			held_local = excluded.held_local, held_remote = excluded.held_remote, allow_deletes = excluded.allow_deletes`,
		s.Pair, at, s.Error, s.HeldLocal, s.HeldRemote, s.AllowDeletes)
	return err
}

// AllowDeletes approves held deletions for the pair's next pass.
func (d *DB) AllowDeletes(ctx context.Context, pair string) error {
	s, err := d.Status(ctx, pair)
	if err != nil {
		return err
	}
	s.AllowDeletes = true
	return d.PutStatus(ctx, s)
}

// ForgetPair drops a removed pair's state.
func (d *DB) ForgetPair(ctx context.Context, pair string) error {
	return d.tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"base", "conflicts", "pair_status"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+t+" WHERE pair = ?", pair); err != nil {
				return err
			}
		}
		return nil
	})
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (d *DB) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
