package ignore

import (
	"strings"
	"testing"
)

func TestMatcher(t *testing.T) {
	m := New(strings.NewReader(`
# comment
*.log
!keep.log
/build/
docs/**/*.tmp
cache/
[Tt]humbs.db
\#hash
`))
	cases := []struct {
		path string
		dir  bool
		want bool
	}{
		{"a.txt", false, false},
		{"report.part", false, true}, // default
		{"notes/.git", true, true},   // default, folder only
		{"notes/.git", false, false},
		{"x/.~lock.doc#", false, true},
		{".kumokeep-123", false, true},
		{"app.log", false, true},
		{"deep/app.log", false, true},
		{"keep.log", false, false}, // negated
		{"build", true, true},      // anchored
		{"src/build", true, false},
		{"build", false, false},      // folder only
		{"build/out.o", false, true}, // inside an ignored folder
		{"docs/a/b/x.tmp", false, true},
		{"docs/x.tmp", false, true},
		{"other/x.tmp", false, false},
		{"a/cache/b/c.txt", false, true},
		{"Thumbs.db", false, true},
		{"thumbs.db", false, true},
		{"#hash", false, true},
		{".kumokeepignore", false, false},
	}
	for _, c := range cases {
		if got := m.Ignored(c.path, c.dir); got != c.want {
			t.Errorf("Ignored(%q, dir=%v) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}
