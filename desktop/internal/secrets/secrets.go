// Package secrets stores the device's refresh token in the Secret Service
// keyring (GNOME Keyring, KWallet), or in a 0600 file when no keyring is
// available (headless machines).
package secrets

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/zalando/go-keyring"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/config"
)

const service = "KumoKeep sync"

// Store keeps one refresh token per server.
type Store struct {
	server string
	file   string // fallback location
	// UsingFile is true when the keyring isn't available.
	UsingFile bool
}

// Open picks the keyring if it works, otherwise the file next to the config.
// KUMOKEEP_SYNC_CREDENTIALS=file forces the file.
func Open(p config.Paths, server string) *Store {
	s := &Store{server: server, file: filepath.Join(p.Config, "credentials")}
	if os.Getenv("KUMOKEEP_SYNC_CREDENTIALS") == "file" {
		s.UsingFile = true
		return s
	}
	// Probe: a missing secret is fine, an unreachable keyring is not.
	if _, err := keyring.Get(service, server); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		s.UsingFile = true
	}
	return s
}

func (s *Store) Load() (string, error) {
	if s.UsingFile {
		b, err := os.ReadFile(s.file)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return strings.TrimSpace(string(b)), err
	}
	v, err := keyring.Get(service, s.server)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func (s *Store) Save(token string) error {
	if s.UsingFile {
		if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
			return err
		}
		return config.WriteFileAtomic(s.file, []byte(token+"\n"), 0o600)
	}
	return keyring.Set(service, s.server, token)
}

// Delete forgets the token (sign out).
func (s *Store) Delete() error {
	if s.UsingFile {
		if err := os.Remove(s.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := keyring.Delete(service, s.server); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}
