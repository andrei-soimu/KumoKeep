package notes

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Any file under /Notes indexes without panicking, and what lands in the
// index is valid UTF-8 within the limits.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", "# Title\n\nBody", "---\ntitle: Hi\ntags: [a, b]\n---\nText", "---\ntags: a, #b c\n...\n",
		"---\n: [\n---\nbroken yaml", "```\ncode\n```\nafter", "\ufeff---\ntitle: x\n---\n",
		"![img](x.png) [link](y) **bold** _it_", "---\na: &a [*a]\n---\n", "\xff\xfe bad utf8",
		"---\ntitle: 5\ntags:\n  - {x: 1}\n  - ok\n---\n",
	} {
		f.Add("note.md", []byte(s))
	}
	f.Fuzz(func(t *testing.T, name string, content []byte) {
		p := parse(name, content)
		for field, v := range map[string]string{"body": p.Body, "text": p.Text, "snippet": p.Snippet} {
			if !utf8.ValidString(v) {
				t.Fatalf("%s isn't UTF-8: %q", field, v)
			}
		}
		if utf8.ValidString(name) && !utf8.ValidString(p.Title) {
			t.Fatalf("title isn't UTF-8: %q", p.Title)
		}
		if n := utf8.RuneCountInString(p.Snippet); n > snippetRunes+1 {
			t.Fatalf("snippet has %d runes", n)
		}
		if strings.Contains(p.Snippet, "\n") || strings.Contains(p.Text, "\n") {
			t.Fatalf("plain text spans lines: %q", p.Snippet)
		}
		if len(p.Tags) > maxTags {
			t.Fatalf("%d tags", len(p.Tags))
		}
		for _, tag := range p.Tags {
			if tag == "" || utf8.RuneCountInString(tag) > 64 {
				t.Fatalf("bad tag %q", tag)
			}
		}
	})
}
