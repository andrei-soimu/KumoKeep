// Package trash moves files to the desktop trash (freedesktop.org Trash
// specification 1.0), so deletions coming from the server are recoverable
// from the file manager.
package trash

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Move moves name (a file or folder) to the trash of the filesystem it is on:
// the home trash ($XDG_DATA_HOME/Trash) if it is on the same filesystem as
// home, otherwise $topdir/.Trash-$uid.
func Move(name string) error {
	name, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	st, err := os.Lstat(name)
	if err != nil {
		return err
	}
	dir, err := trashDir(name, st)
	if err != nil {
		return err
	}
	for _, sub := range []string{"files", "info"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	base := filepath.Base(name)
	for i := 1; i < 10000; i++ {
		candidate := base
		if i > 1 {
			candidate = numbered(base, i)
		}
		info := filepath.Join(dir, "info", candidate+".trashinfo")
		// Reserve the name atomically through the info file, as the spec asks.
		f, err := os.OpenFile(info, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "[Trash Info]\nPath=%s\nDeletionDate=%s\n",
			escapePath(name), time.Now().Format("2006-01-02T15:04:05"))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(name, filepath.Join(dir, "files", candidate))
		}
		if err != nil {
			os.Remove(info)
			return err
		}
		return nil
	}
	return errors.New("trash: no free name")
}

func numbered(base string, i int) string {
	ext := filepath.Ext(base)
	if ext == base {
		ext = ""
	}
	return strings.TrimSuffix(base, ext) + "." + strconv.Itoa(i) + ext
}

// escapePath percent-encodes a path for the Path= key, keeping slashes.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

func trashDir(name string, st fs.FileInfo) (string, error) {
	dev := device(st)
	home := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(home) {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(h, ".local", "share")
	}
	homeTrash := filepath.Join(home, "Trash")
	if err := os.MkdirAll(homeTrash, 0o700); err == nil {
		if hs, err := os.Stat(homeTrash); err == nil && device(hs) == dev {
			return homeTrash, nil
		}
	}
	top := topDir(filepath.Dir(name), dev)
	uid := strconv.Itoa(os.Getuid())
	// $topdir/.Trash/$uid, only if .Trash is a real sticky folder.
	if ts, err := os.Lstat(filepath.Join(top, ".Trash")); err == nil && ts.IsDir() && ts.Mode()&os.ModeSticky != 0 {
		return filepath.Join(top, ".Trash", uid), nil
	}
	return filepath.Join(top, ".Trash-"+uid), nil
}

// topDir is the mount point: the highest ancestor on the same device.
func topDir(dir string, dev uint64) string {
	for {
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		ps, err := os.Stat(parent)
		if err != nil || device(ps) != dev {
			return dir
		}
		dir = parent
	}
}

func device(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}
