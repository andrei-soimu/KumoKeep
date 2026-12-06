package files

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// MaxNameBytes is the Linux filename limit.
const MaxNameBytes = 255

// NormalizeName validates a file or folder name and returns it in Unicode NFC,
// so the same name typed on different systems (macOS uses NFD) is one file.
func NormalizeName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", ErrInvalidName
	}
	n := norm.NFC.String(name)
	if n == "" || n == "." || n == ".." || len(n) > MaxNameBytes || strings.TrimSpace(n) == "" {
		return "", ErrInvalidName
	}
	for _, r := range n {
		if r == '/' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", ErrInvalidName
		}
	}
	return n, nil
}

// SplitPath turns "/a/b/c" into normalised segments ["a", "b", "c"]. "/" and "" are the root.
func SplitPath(p string) ([]string, error) {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil, nil
	}
	parts := strings.Split(p, "/")
	for i, s := range parts {
		n, err := NormalizeName(s)
		if err != nil {
			return nil, err
		}
		parts[i] = n
	}
	return parts, nil
}

// JoinPath joins a parent path ("/" for the root) and a child name.
func JoinPath(parent, name string) string {
	if parent == "/" {
		return "/" + name
	}
	return parent + "/" + name
}

// numberedName returns "name (i).ext", used when restoring into an occupied
// name. A long name is shortened before the number so the result still fits
// in MaxNameBytes.
func numberedName(name string, i int) string {
	ext := path.Ext(name)
	if ext == name || len(ext) > 16 { // ".bashrc", or not really an extension
		ext = ""
	}
	suffix := fmt.Sprintf(" (%d)%s", i, ext)
	return cutUTF8(strings.TrimSuffix(name, ext), MaxNameBytes-len(suffix)) + suffix
}

// cutUTF8 shortens s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// diskPath maps a node path to its location inside the user's data root.
func diskPath(nodePath string) string {
	return path.Join("files", nodePath)
}

func trashPath(id string) string  { return path.Join(".trash", id) }
func uploadPath(id string) string { return path.Join(".uploads", id) }
