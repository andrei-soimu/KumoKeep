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

// conflictName is "name (conflict from host 2026-11-28 14.03).ext". A long
// name is shortened before the label so the result stays within 255 bytes.
func conflictName(name, host string, t time.Time, n int) string {
	ext := path.Ext(name)
	if ext == name || len(ext) > 16 {
		ext = ""
	}
	label := fmt.Sprintf(" (conflict from %s %s", host, t.Format("2006-01-02 15.04"))
	if n > 1 {
		label += fmt.Sprintf(" %d", n)
	}
	label += ")" + ext
	return cutUTF8(strings.TrimSuffix(name, ext), 255-len(label)) + label
}

// cutUTF8 shortens s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
