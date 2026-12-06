package files

import (
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var nameSeeds = []string{
	"report.pdf", "", ".", "..", " ", "a/b", `a\b`, "tab\there", "café", "café",
	".bashrc", "archive.tar.gz", "\xff", strings.Repeat("é", 127) + ".txt", strings.Repeat("x", 255),
}

// A name the server accepts is safe to use as one path segment on disk.
func FuzzNormalizeName(f *testing.F) {
	for _, s := range nameSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		n, err := NormalizeName(name)
		if err != nil {
			if n != "" {
				t.Fatalf("error with a name: %q", n)
			}
			return
		}
		if !utf8.ValidString(n) || !norm.NFC.IsNormalString(n) {
			t.Fatalf("not NFC UTF-8: %q", n)
		}
		if n == "." || n == ".." || len(n) > MaxNameBytes || strings.TrimSpace(n) == "" ||
			strings.ContainsAny(n, "/\\\x00\x7f") {
			t.Fatalf("unsafe name accepted: %q", n)
		}
		if again, err := NormalizeName(n); err != nil || again != n {
			t.Fatalf("not idempotent: %q -> %q, %v", n, again, err)
		}
		if parts, err := SplitPath(JoinPath("/", n)); err != nil || len(parts) != 1 || parts[0] != n {
			t.Fatalf("path round trip: %q -> %q, %v", n, parts, err)
		}
	})
}

// Restoring into an occupied name must give a name the server accepts.
func FuzzNumberedName(f *testing.F) {
	for _, s := range nameSeeds {
		f.Add(s, 2)
	}
	f.Add(strings.Repeat("a", 251)+".txt", 1000)
	f.Fuzz(func(t *testing.T, name string, i int) {
		n, err := NormalizeName(name)
		if err != nil || i < 2 || i > 1000 {
			return
		}
		got := numberedName(n, i)
		if _, err := NormalizeName(got); err != nil {
			t.Fatalf("numberedName(%q, %d) = %q: %v", n, i, got, err)
		}
		if got == n {
			t.Fatalf("numberedName(%q, %d) didn't change the name", n, i)
		}
	})
}
