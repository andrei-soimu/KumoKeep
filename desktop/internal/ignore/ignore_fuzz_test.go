package ignore

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// The ignore file is user-written: any content builds a matcher without
// panicking, and a plain name (no pattern characters) matches exactly that
// name, in any folder.
func FuzzIgnore(f *testing.F) {
	for _, s := range []string{
		"build/", "*.log", "!keep.log", "/root-only", "**/cache/**", "a[bc]d", "[!x]y", "[unclosed",
		`\#hash`, "café.txt", "日本語/", "x\\y", "a**b", "?", "[a-]", "[]]",
	} {
		f.Add(s, "dir/"+s)
	}
	f.Fuzz(func(t *testing.T, pattern, rel string) {
		m := New(strings.NewReader(pattern))
		m.Ignored(rel, false)
		m.Ignored(rel, true)

		name := strings.TrimSpace(pattern)
		if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "*?[]\\!#/\n\r\t") || name != pattern {
			return
		}
		if !m.Match(name, false) || !m.Match("some/folder/"+name, false) {
			t.Fatalf("pattern %q doesn't match itself", pattern)
		}
	})
}
