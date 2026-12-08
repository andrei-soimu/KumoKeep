package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeKeyring is a keyring that can be switched off, like one that isn't
// started or unlocked yet.
type fakeKeyring struct {
	down bool
	m    map[string]string
}

var errDown = errors.New("org.freedesktop.secrets: not provided")

func (f *fakeKeyring) Get(s, u string) (string, error) {
	if f.down {
		return "", errDown
	}
	v, ok := f.m[s+"/"+u]
	if !ok {
		return "", errNotFound
	}
	return v, nil
}

func (f *fakeKeyring) Set(s, u, p string) error {
	if f.down {
		return errDown
	}
	f.m[s+"/"+u] = p
	return nil
}

func (f *fakeKeyring) Delete(s, u string) error {
	if f.down {
		return errDown
	}
	if _, ok := f.m[s+"/"+u]; !ok {
		return errNotFound
	}
	delete(f.m, s+"/"+u)
	return nil
}

func newStore(t *testing.T) (*Store, *fakeKeyring) {
	t.Helper()
	kr := &fakeKeyring{m: map[string]string{}}
	return &Store{server: "https://cloud.example.com", file: filepath.Join(t.TempDir(), "credentials"), kr: kr}, kr
}

func load(t *testing.T, s *Store) string {
	t.Helper()
	v, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return v
}

func TestKeyringRoundTrip(t *testing.T) {
	s, kr := newStore(t)
	if v := load(t, s); v != "" {
		t.Fatalf("empty store gave %q", v)
	}
	if err := s.Save("t1"); err != nil {
		t.Fatal(err)
	}
	if v := load(t, s); v != "t1" || kr.m[service+"/"+s.server] != "t1" {
		t.Fatalf("got %q, keyring %v", v, kr.m)
	}
	if s.UsingFile() {
		t.Fatal("token went to the file with a working keyring")
	}
	if err := s.Delete(); err != nil {
		t.Fatal(err)
	}
	if v := load(t, s); v != "" {
		t.Fatalf("after Delete: %q", v)
	}
}

// At boot the keyring may not be up yet: that must not read as signed out.
func TestKeyringNotReadyIsNotSignedOut(t *testing.T) {
	s, kr := newStore(t)
	if err := s.Save("t1"); err != nil {
		t.Fatal(err)
	}
	kr.down = true
	v, err := s.Load()
	if !errors.Is(err, ErrKeyringUnavailable) || v != "" {
		t.Fatalf("Load with the keyring down = %q, %v; want ErrKeyringUnavailable", v, err)
	}
	if s.KeyringAvailable() {
		t.Fatal("KeyringAvailable with the keyring down")
	}
	kr.down = false
	if v := load(t, s); v != "t1" {
		t.Fatalf("once the keyring is back: %q", v)
	}
}

// A token rotated while the keyring was away goes to the file, and must win
// over the older one still in the keyring: presenting a spent token signs
// the device out.
func TestTokenSavedWhileKeyringAwayWins(t *testing.T) {
	s, kr := newStore(t)
	if err := s.Save("old"); err != nil {
		t.Fatal(err)
	}
	kr.down = true
	if err := s.Save("new"); err != nil {
		t.Fatalf("Save with the keyring down: %v", err)
	}
	if !s.UsingFile() {
		t.Fatal("UsingFile false with the token in the file")
	}
	if fi, err := os.Stat(s.file); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v, %v", fi, err)
	}
	kr.down = false
	if v := load(t, s); v != "new" {
		t.Fatalf("got %q, want the newer token from the file", v)
	}
	// The next save moves it back into the keyring.
	if err := s.Save("newer"); err != nil {
		t.Fatal(err)
	}
	if s.UsingFile() {
		t.Fatal("file left behind after the keyring took the token")
	}
	if v := load(t, s); v != "newer" {
		t.Fatalf("got %q", v)
	}
}

// Without any keyring (a headless machine) the file is used throughout,
// and signing out still works.
func TestNoKeyringUsesFile(t *testing.T) {
	s, kr := newStore(t)
	kr.down = true
	if v, err := s.Load(); !errors.Is(err, ErrKeyringUnavailable) || v != "" {
		t.Fatalf("before signing in: %q, %v", v, err)
	}
	if err := s.Save("t1"); err != nil {
		t.Fatal(err)
	}
	if v := load(t, s); v != "t1" {
		t.Fatalf("got %q", v)
	}
	if err := s.Delete(); err != nil {
		t.Fatalf("Delete without a keyring: %v", err)
	}
	if s.UsingFile() {
		t.Fatal("file left after Delete")
	}
}

func TestForcedFile(t *testing.T) {
	s, kr := newStore(t)
	s.forceFile = true
	if err := s.Save("t1"); err != nil {
		t.Fatal(err)
	}
	if len(kr.m) != 0 {
		t.Fatalf("keyring used: %v", kr.m)
	}
	if v := load(t, s); v != "t1" || !s.UsingFile() {
		t.Fatalf("got %q", v)
	}
	if err := os.Remove(s.file); err != nil {
		t.Fatal(err)
	}
	if v := load(t, s); v != "" {
		t.Fatalf("missing file gave %q", v)
	}
}
