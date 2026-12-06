// Package config holds the sync client's settings and XDG paths.
//
//	$XDG_CONFIG_HOME/kumokeep/config.json   server, device, folder pairs
//	$XDG_STATE_HOME/kumokeep/sync.db        sync state (see internal/state)
//	$XDG_RUNTIME_DIR/kumokeep/              lock file, control socket (see internal/control)
package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Paths are the directories the client uses.
type Paths struct {
	Config  string // config.json, credentials file fallback
	State   string // sync.db
	Data    string // vault backups
	Runtime string // lock file, control socket
}

// DefaultPaths follows the XDG base directory spec.
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	xdg := func(env, fallback string) string {
		if v := os.Getenv(env); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, fallback)
	}
	p := Paths{
		Config: filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "kumokeep"),
		State:  filepath.Join(xdg("XDG_STATE_HOME", ".local/state"), "kumokeep"),
		Data:   filepath.Join(xdg("XDG_DATA_HOME", ".local/share"), "kumokeep"),
	}
	if rt := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(rt) {
		p.Runtime = filepath.Join(rt, "kumokeep")
	} else {
		p.Runtime = p.State
	}
	return p, nil
}

func (p Paths) ConfigFile() string { return filepath.Join(p.Config, "config.json") }
func (p Paths) StateDB() string    { return filepath.Join(p.State, "sync.db") }
func (p Paths) LockFile() string   { return filepath.Join(p.Runtime, "sync.lock") }
func (p Paths) SocketFile() string { return filepath.Join(p.Runtime, "sync.sock") }

// VaultBackups is the folder of password vault backups.
func (p Paths) VaultBackups() string { return filepath.Join(p.Data, "vault-backups") }

// MkdirAll creates the directories, private to the user.
func (p Paths) MkdirAll() error {
	for _, d := range []string{p.Config, p.State, p.Runtime} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Pair maps a local folder to a server folder. Both sides sync both ways.
type Pair struct {
	ID     string `json:"id"`
	Local  string `json:"local"`  // absolute, cleaned
	Remote string `json:"remote"` // server path, "/" or "/Notes"
}

type Config struct {
	Server     string `json:"server,omitempty"` // origin, e.g. https://cloud.example.com
	DeviceID   string `json:"device_id,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Pairs      []Pair `json:"pairs"`
	// Paused: the daemon doesn't sync until resumed.
	Paused bool `json:"paused,omitempty"`
}

// Load reads the config; a missing file is an empty config.
func Load(p Paths) (*Config, error) {
	b, err := os.ReadFile(p.ConfigFile())
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", p.ConfigFile(), err)
	}
	return &c, nil
}

// Save writes the config atomically, readable only by the user.
func (c *Config) Save(p Paths) error {
	if err := os.MkdirAll(p.Config, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(p.ConfigFile(), append(b, '\n'), 0o600)
}

// WriteFileAtomic writes via a temporary file and rename.
func WriteFileAtomic(name string, data []byte, perm fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

// ParseServer validates a server address and returns its origin. HTTPS is
// required except for loopback addresses (development).
func ParseServer(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrInvalidServer
	}
	switch u.Scheme {
	case "https":
	case "http":
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return "", ErrInsecureServer
		}
	default:
		return "", ErrInvalidServer
	}
	return u.Scheme + "://" + u.Host, nil
}

var (
	ErrInvalidServer  = errors.New("invalid server address")
	ErrInsecureServer = errors.New("the server must use https")
	ErrPairOverlap    = errors.New("folder pairs overlap")
	ErrPairNotFound   = errors.New("no such folder pair")
	ErrBadLocal       = errors.New("the local folder must be an existing folder")
	ErrBadRemote      = errors.New("invalid server folder")
)

// NewPair validates and normalises a pair against the existing ones.
//
// Local folders may not be equal or nested. Server folders may be nested (a
// pair on a parent folder skips folders covered by a more specific pair) but
// not equal.
func (c *Config) NewPair(local, remote string) (Pair, error) {
	local, err := filepath.Abs(local)
	if err != nil {
		return Pair{}, ErrBadLocal
	}
	local = filepath.Clean(local)
	if fi, err := os.Stat(local); err != nil || !fi.IsDir() {
		return Pair{}, ErrBadLocal
	}
	if real, err := filepath.EvalSymlinks(local); err == nil {
		local = real // compare real paths, so a symlinked alias can't overlap
	}
	if remote == "" || strings.ContainsRune(remote, '\\') {
		return Pair{}, ErrBadRemote
	}
	for _, seg := range strings.Split(remote, "/") {
		if seg == ".." || seg == "." {
			return Pair{}, ErrBadRemote
		}
	}
	remote = path.Clean("/" + remote)
	for _, p := range c.Pairs {
		if within(local, p.Local) || within(p.Local, local) || p.Remote == remote {
			return Pair{}, fmt.Errorf("%w: %s ↔ %s", ErrPairOverlap, p.Local, p.Remote)
		}
	}
	return Pair{ID: newID(), Local: local, Remote: remote}, nil
}

// within reports whether a is b or inside it.
func within(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+string(filepath.Separator)) || b == "/"
}

// Pair returns the pair with this id, or with this local folder.
func (c *Config) Pair(idOrLocal string) (Pair, error) {
	abs, _ := filepath.Abs(idOrLocal)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	for _, p := range c.Pairs {
		if p.ID == idOrLocal || p.Local == abs {
			return p, nil
		}
	}
	return Pair{}, ErrPairNotFound
}

// Excluded returns the server folders inside p.Remote that belong to more
// specific pairs, as paths relative to p.Remote ("Notes", "Photos").
func (c *Config) Excluded(p Pair) []string {
	var out []string
	for _, o := range c.Pairs {
		if o.ID == p.ID || o.Remote == p.Remote {
			continue
		}
		if p.Remote == "/" {
			out = append(out, strings.TrimPrefix(o.Remote, "/"))
		} else if strings.HasPrefix(o.Remote, p.Remote+"/") {
			out = append(out, strings.TrimPrefix(o.Remote, p.Remote+"/"))
		}
	}
	return out
}

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}
