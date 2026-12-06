package notes

import (
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		name, content string
		title         string
		tags          []string
		snippet       string
	}{
		{"Ideas.md", "Plain *text* with a [link](https://x).\n", "Ideas", nil, "Plain text with a link."},
		{"Ideas.md", "\ufeff---\ntitle: Big plans\ntags: [work, Ideas, work]\n---\n# Heading\n\n- [ ] do it\n", "Big plans",
			[]string{"work", "Ideas"}, "Heading do it"},
		{"a.md", "---\ntags: '#home, garden'\n---\nbody", "a", []string{"home", "garden"}, "body"},
		{"a.md", "---\ntags:\n  - one\n  - two\n...\ntext", "a", []string{"one", "two"}, "text"},
		// Not front matter: no closing line, or invalid YAML.
		{"a.md", "---\njust a rule", "a", nil, "just a rule"},
		{"a.md", "---\n: : :\n---\nx", "a", nil, ": : : x"},
		{"a.md", "```go\ncode()\n```\n![img](a.png) after", "a", nil, "after"},
		// Tables read as their cells' text.
		{"a.md", "Spring\n\n| Plant | Sow |\n|---|:--:|\n| *Tomato* | March |\n", "a", nil, "Spring Plant Sow Tomato March"},
	} {
		p := parse(c.name, []byte(c.content))
		if p.Title != c.title || !slices.Equal(p.Tags, c.tags) || p.Snippet != c.snippet {
			t.Errorf("%q: got title %q tags %q snippet %q", c.content, p.Title, p.Tags, p.Snippet)
		}
	}
}

func TestMatchQuery(t *testing.T) {
	for in, want := range map[string]string{
		`città nuova`: `"città"* "nuova"*`,
		`a"b OR c*`:   `"a""b"* "OR"* "c"*`,
		`  ( ) "" * `: ``,
	} {
		if got := matchQuery(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
}

func TestSegments(t *testing.T) {
	got := segments("one " + markOpen + "two" + markClose + " three")
	want := []Segment{{"one ", false}, {"two", true}, {" three", false}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestRelPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/Notes/a.md": true, "/Notes/Work/a.md": true, "/Notes": false, "/Other/a.md": false,
		"/Notes/.obsidian/a.md": false, "/Notes/Work/.hidden.md": false, "/Notesx/a.md": false,
	} {
		if _, ok := relPath(p); ok != want {
			t.Errorf("%s: %v", p, ok)
		}
	}
}
