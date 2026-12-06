package syncengine

import (
	"strings"
	"testing"
	"time"
)

// A conflict copy's name must be one the server and the local file system
// accept, whatever the original name and host.
func FuzzConflictName(f *testing.F) {
	for _, s := range []string{"report.pdf", ".bashrc", "noext", "a.verylongextensionthatisnotreal", strings.Repeat("é", 120) + ".txt", strings.Repeat("x", 255)} {
		f.Add(s, "laptop", 1)
		f.Add(s, strings.Repeat("h", 64), 12)
	}
	f.Fuzz(func(t *testing.T, name, host string, n int) {
		name, ok := validName(name)
		if !ok || n < 1 || n > 100 {
			return
		}
		if _, ok := validName(host); !ok || len(host) > 64 {
			return // hostnames are at most 64 bytes, and are themselves valid names
		}
		got := conflictName(name, host, time.Date(2026, 11, 28, 14, 3, 0, 0, time.UTC), n)
		if _, ok := validName(got); !ok {
			t.Fatalf("conflictName(%q) = %q (%d bytes) isn't a valid name", name, got, len(got))
		}
		if got == name {
			t.Fatalf("conflictName(%q) didn't change it", name)
		}
	})
}

// Names from the server go straight into local paths.
func FuzzValidName(f *testing.F) {
	for _, s := range []string{"a", ".", "..", "a/b", `a\b`, "\x00", "café", " ", strings.Repeat("y", 256)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		n, ok := validName(name)
		if !ok {
			return
		}
		if n == "." || n == ".." || strings.ContainsAny(n, "/\\\x00") || len(n) > 255 || n == "" {
			t.Fatalf("unsafe name accepted: %q", n)
		}
		if again, ok := validName(n); !ok || again != n {
			t.Fatalf("not idempotent: %q", n)
		}
		if joinRel("dir", n) != "dir/"+n || parentRel(joinRel("dir", n)) != "dir" || baseName(joinRel("dir", n)) != n {
			t.Fatalf("path helpers disagree for %q", n)
		}
	})
}
