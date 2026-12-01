package syncengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/andrei-soimu/KumoKeep/desktop/internal/ignore"
	"github.com/andrei-soimu/KumoKeep/desktop/internal/state"
)

// localItem is a file or folder found in a pair's local folder.
type localItem struct {
	Path    string
	Kind    string
	Size    int64
	MtimeNs int64
	SHA256  string // files only; computed when the base can't vouch for it
	info    fs.FileInfo
}

func (l *localItem) IsDir() bool { return l.Kind == "dir" }

// localScan is the result of walking a pair's folder.
type localScan struct {
	items map[string]*localItem
	// keep holds paths the engine must not touch this pass and whose folders
	// must not be deleted: files still being written, and entries it can't
	// sync (symlinks, devices, names the server doesn't allow).
	keep     map[string]bool
	busy     bool // something was still being written: scan again soon
	warnings []string
}

type scanner struct {
	root     *os.Root
	ignore   *ignore.Matcher
	excluded map[string]bool // relative paths that belong to other pairs
	base     map[string]state.Entry
	settle   time.Duration
	now      time.Time
	out      *localScan
}

func scanLocal(ctx context.Context, root *os.Root, m *ignore.Matcher, excluded map[string]bool, base map[string]state.Entry, settle time.Duration, now time.Time) (*localScan, error) {
	s := &scanner{root: root, ignore: m, excluded: excluded, base: base, settle: settle, now: now,
		out: &localScan{items: map[string]*localItem{}, keep: map[string]bool{}}}
	return s.out, s.dir(ctx, "")
}

func (s *scanner) dir(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := s.root.Open(dirArg(rel))
	if err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	f.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		raw := e.Name()
		name, ok := validName(raw)
		if !ok {
			s.skip(joinRel(rel, raw), "name not allowed on the server")
			continue
		}
		p := joinRel(rel, name)
		if s.excluded[p] {
			continue // another pair's folder; its own pair syncs it
		}
		if name != raw {
			// Not NFC (copied from macOS): rename, like the server does.
			if _, err := s.root.Lstat(p); err == nil {
				s.skip(joinRel(rel, raw), "another file has the same name in a different Unicode form")
				continue
			}
			if err := s.root.Rename(joinRel(rel, raw), p); err != nil {
				s.skip(joinRel(rel, raw), "can't normalise the name: "+err.Error())
				continue
			}
		}
		fi, err := s.root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		isDir := fi.IsDir()
		if s.ignore.Ignored(p, isDir) {
			continue
		}
		switch {
		case isDir:
			s.out.items[p] = &localItem{Path: p, Kind: "dir", info: fi}
			if err := s.dir(ctx, p); err != nil {
				return err
			}
		case fi.Mode().IsRegular():
			if err := s.file(p, fi); err != nil {
				return err
			}
		default:
			s.skip(p, "symlinks and special files aren't synced")
		}
	}
	return nil
}

func (s *scanner) file(p string, fi fs.FileInfo) error {
	it := &localItem{Path: p, Kind: "file", Size: fi.Size(), MtimeNs: fi.ModTime().UnixNano(), info: fi}
	if b, ok := s.base[p]; ok && !b.IsDir() && b.Size == it.Size && b.MtimeNs == it.MtimeNs {
		it.SHA256 = b.SHA256 // unchanged since the last sync: no need to read it
		s.out.items[p] = it
		return nil
	}
	if s.now.Sub(fi.ModTime()) < s.settle {
		s.out.keep[p] = true // still being written; next pass
		s.out.busy = true
		return nil
	}
	sum, err := hashFile(s.root, p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		s.skip(p, "can't read: "+err.Error())
		return nil
	}
	now, err := s.root.Lstat(p)
	if err != nil || !sameStat(fi, now) {
		s.out.keep[p] = true // changed while hashing
		s.out.busy = true
		return nil
	}
	it.SHA256 = sum
	s.out.items[p] = it
	return nil
}

func (s *scanner) skip(p, why string) {
	s.out.keep[p] = true
	s.out.warnings = append(s.out.warnings, p+": "+why)
}

func hashFile(root *os.Root, p string) (string, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sameStat(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode().Type() == b.Mode().Type()
}

// dirArg maps the pair root ("") to "." for os.Root calls.
func dirArg(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}
