// Package secrets stores the device's refresh token in the Secret Service
// keyring (GNOME Keyring, KWallet), or in a 0600 file when no keyring is
// available (headless machines).
//
// The keyring may not be ready when the daemon starts at boot: it starts
// with the user's systemd instance, often before the desktop has started or
// unlocked the keyring. So the keyring is asked again on every use, never
// written off for the whole run, and a token that can't be read yet is
// ErrKeyringUnavailable (wait and retry), not a missing token (signed out).
//
// The file, when it exists, always holds the newest token: a token saved
// while the keyring was away goes there, and moves into the keyring (the
// file is removed) at the next save that reaches it. Reading the keyring
// first could hand back an older, already spent token, and presenting one
// signs the device out.
package secrets

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
)

const service = "KumoKeep sync"

// ErrKeyringUnavailable means the keyring couldn't be reached (not started
// yet, or locked) and no token is in the file: try again later.
var ErrKeyringUnavailable = errors.New("the system keyring isn't available yet (locked, or not started)")

// backend is the keyring; tests replace it.
type backend interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
	Delete(service, user string) error
}

type osKeyring struct{}

func (osKeyring) Get(s, u string) (string, error) { return keyring.Get(s, u) }
func (osKeyring) Set(s, u, p string) error        { return keyring.Set(s, u, p) }
func (osKeyring) Delete(s, u string) error        { return keyring.Delete(s, u) }

var errNotFound = keyring.ErrNotFound

// Store keeps one refresh token per server.
type Store struct {
	server    string
	file      string // fallback location
	forceFile bool   // KUMOKEEP_SYNC_CREDENTIALS=file
	kr        backend
}

// Open returns the store for server. KUMOKEEP_SYNC_CREDENTIALS=file uses
// only the file.
func Open(p config.Paths, server string) *Store {
	return &Store{
		server:    server,
		file:      filepath.Join(p.Config, "credentials"),
		forceFile: os.Getenv("KUMOKEEP_SYNC_CREDENTIALS") == "file",
		kr:        osKeyring{},
	}
}

// UsingFile reports whether the token is in the file rather than the
// keyring.
func (s *Store) UsingFile() bool {
	if s.forceFile {
		return true
	}
	_, err := os.Stat(s.file)
	return err == nil
}

// KeyringAvailable reports whether the keyring answers now.
func (s *Store) KeyringAvailable() bool {
	if s.forceFile {
		return false
	}
	_, err := s.kr.Get(service, s.server)
	return err == nil || errors.Is(err, errNotFound)
}

// Load returns the token, or "" if there is none (signed out).
func (s *Store) Load() (string, error) {
	if v, ok, err := s.readFile(); ok || err != nil || s.forceFile {
		return v, err
	}
	v, err := s.kr.Get(service, s.server)
	switch {
	case err == nil:
		return v, nil
	case errors.Is(err, errNotFound):
		return "", nil
	default:
		return "", fmt.Errorf("%w: %v", ErrKeyringUnavailable, err)
	}
}

// Save stores token in the keyring, or in the file if the keyring can't be
// reached.
func (s *Store) Save(token string) error {
	if !s.forceFile && s.kr.Set(service, s.server, token) == nil {
		if err := os.Remove(s.file); err == nil || errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		// The file stays, so it must hold the new token too.
	}
	if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
		return err
	}
	return config.WriteFileAtomic(s.file, []byte(token+"\n"), 0o600)
}

// Delete forgets the token (sign out). A keyring that can't be reached is
// left as it is: there may be none (headless), and a token left there is
// spent or revoked, and replaced by the next sign-in's.
func (s *Store) Delete() error {
	if err := os.Remove(s.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !s.forceFile {
		_ = s.kr.Delete(service, s.server)
	}
	return nil
}

// readFile reads the file; ok is false if there is none.
func (s *Store) readFile() (string, bool, error) {
	b, err := os.ReadFile(s.file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(string(b)), true, nil
}
