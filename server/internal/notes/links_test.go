package notes

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestLinkKeys(t *testing.T) {
	body := "See [[Plan]], [[plan|the plan]] (once), [[Work/Goals#Q1|goals]] and [[ Trips/Rome.md ]].\n" +
		"Files: [budget](Budget%202026.md), [up](../Home/Packing.md), [top](/Inbox.md#todo), [x](<Two words.md>).\n" +
		"Not links: ![[photo.png]], ![img](a.md), [web](https://example.com/a.md), [anchor](#plan), [pdf](a.pdf), [[#Heading]], [[]].\n" +
		"`[[In code]]` and\n```\n[[Fenced]]\n```\n    [[Indented code]]\n"
	got := linkKeys(body, "Work/Ideas.md")
	want := []string{
		"name:plan", "path:work/goals", "path:trips/rome",
		"path:work/budget 2026", "path:home/packing", "path:inbox", "path:work/two words",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if k := HrefKey("../../escape.md", "Work/Ideas.md"); k != "" {
		t.Errorf("escape: %q", k)
	}
}

func TestResolve(t *testing.T) {
	all := []noteRef{
		refOf(Note{ID: "1", Path: "Plan.md", Notebook: "", Title: "Plan"}),
		refOf(Note{ID: "2", Path: "Work/Plan.md", Notebook: "Work", Title: "Plan"}),
		refOf(Note{ID: "3", Path: "Home/Garden plan.md", Notebook: "Home", Title: "Garden plan"}),
		refOf(Note{ID: "4", Path: "Home/2026-05-01.md", Notebook: "Home", Title: "Saturday"}),
		refOf(Note{ID: "5", Path: "Travel/Plan.md", Notebook: "Travel", Title: "Plan"}),
	}
	for _, c := range []struct{ key, from, want string }{
		{"name:plan", "Work", "2"},      // same notebook first
		{"name:plan", "Home", "1"},      // else nearest the top
		{"name:plan", "Other", "1"},     //
		{"name:garden plan", "", "3"},   // by title
		{"name:saturday", "Work", "4"},  // title from front matter
		{"name:2026-05-01", "", "4"},    // or file name
		{"path:travel/plan", "", "5"},   // a path is exact
		{"path:plan", "Work", "1"},      //
		{"name:nothing", "", ""},        //
		{"path:work/garden plan", "", ""},
	} {
		n, ok := resolve(c.key, c.from, all)
		if got := map[bool]string{true: n.ID}[ok]; got != c.want {
			t.Errorf("%s from %q: %q, want %q", c.key, c.from, got, c.want)
		}
	}
}

func TestSnippetLinks(t *testing.T) {
	p := parse("a.md", []byte("Read [[Plan|the plan]] and [[Goals]] ![[photo.png]] today"))
	if p.Snippet != "Read the plan and Goals today" {
		t.Errorf("snippet %q", p.Snippet)
	}
}

// testdata/link_keys.json is shared with the web and mobile clients.
func TestLinkKeyVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/link_keys.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Wiki [][2]string
		Href [][3]string
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Wiki {
		if got := WikiKey(c[0]); got != c[1] {
			t.Errorf("wiki %q: %q, want %q", c[0], got, c[1])
		}
	}
	for _, c := range v.Href {
		if got := HrefKey(c[0], c[1]); got != c[2] {
			t.Errorf("href %q from %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
