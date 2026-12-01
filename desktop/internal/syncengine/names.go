package syncengine

import (
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// validName mirrors the server's name rules (server/internal/files/names.go):
// UTF-8, 1-255 bytes, no '/', '\' or control characters, not "." or "..".
// It returns the NFC form the server stores.
func validName(name string) (string, bool) {
	if !utf8.ValidString(name) {
		return "", false
	}
	n := norm.NFC.String(name)
	if n == "" || n == "." || n == ".." || len(n) > 255 || strings.TrimSpace(n) == "" {
		return "", false
	}
	for _, r := range n {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return n, true
}

// joinRel joins a relative folder path ("" for the pair root) and a name.
func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func parentRel(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

func baseName(p string) string { return path.Base(p) }

func depth(p string) int { return strings.Count(p, "/") }

// under reports whether p is inside folder dir (not dir itself).
func under(p, dir string) bool { return strings.HasPrefix(p, dir+"/") }

// conflictName is "name (conflict from host 2026-11-28 14.03).ext".
func conflictName(name, host string, t time.Time, n int) string {
	ext := path.Ext(name)
	if ext == name || len(ext) > 16 {
		ext = ""
	}
	label := fmt.Sprintf("conflict from %s %s", host, t.Format("2006-01-02 15.04"))
	if n > 1 {
		label += fmt.Sprintf(" %d", n)
	}
	return fmt.Sprintf("%s (%s)%s", strings.TrimSuffix(name, ext), label, ext)
}
