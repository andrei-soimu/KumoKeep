package httpserver

import (
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type notesList struct {
	Notes []noteDTO `json:"notes"`
}

type notesOverview struct {
	FolderID  *string `json:"folder_id"`
	Total     int     `json:"total"`
	Notebooks []struct {
		Path  string `json:"path"`
		Count int    `json:"count"`
	} `json:"notebooks"`
	Tags []struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	} `json:"tags"`
}

func (e *testEnv) notes(t *testing.T, query string) []noteDTO {
	t.Helper()
	r := e.do(t, "GET", "/api/v1/notes"+query, "", nil)
	if r.StatusCode != 200 {
		t.Fatalf("list %s: %d %+v", query, r.StatusCode, decodeError(t, r))
	}
	return decodeJSONBody[notesList](t, r).Notes
}

func titles(ns []noteDTO) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Title)
	}
	slices.Sort(out)
	return out
}

func TestNotesFlow(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")

	// Nothing yet, and no Notes folder.
	ov := decodeJSONBody[notesOverview](t, e.do(t, "GET", "/api/v1/notes/overview", "", nil))
	if ov.FolderID != nil || ov.Total != 0 || len(e.notes(t, "")) != 0 {
		t.Fatalf("empty: %+v", ov)
	}

	// Creating a note makes /Notes and the notebook; names come from titles.
	r := e.do(t, "POST", "/api/v1/notes", `{"notebook":"Work/2026","title":"Città plans","content":"---\ntags: [work, travel]\n---\nVisit the **old town**.\n"}`, nil)
	city := decodeJSONBody[noteDTO](t, r)
	if r.StatusCode != 201 || city.Path != "Work/2026/Città plans.md" || city.Notebook != "Work/2026" ||
		!slices.Equal(city.Tags, []string{"work", "travel"}) || city.Snippet != "Visit the old town." {
		t.Fatalf("create: %d %+v", r.StatusCode, city)
	}
	r = e.do(t, "POST", "/api/v1/notes", `{"notebook":"Work/2026","title":"Città plans"}`, nil)
	if dup := decodeJSONBody[noteDTO](t, r); dup.Path != "Work/2026/Città plans 2.md" {
		t.Fatalf("second with the same title: %+v", dup)
	}
	e.do(t, "POST", "/api/v1/notes", `{"title":"Groceries","content":"milk, eggs"}`, nil)
	if r := e.do(t, "POST", "/api/v1/notes", `{"title":"  "}`, nil); decodeError(t, r).Error != "invalid_title" {
		t.Fatalf("empty title: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/v1/notes", `{"title":"x","notebook":".secret"}`, nil); decodeError(t, r).Error != "invalid_notebook" {
		t.Fatalf("hidden notebook: %d", r.StatusCode)
	}

	// Files written any other way are notes too (a sync client, WebDAV…);
	// other files and dot-folders aren't.
	notesID := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/Notes", "", nil)).ID
	e.tusUpload(t, notesID, "Synced.markdown", "---\ntitle: From the laptop\n---\nperché no", 100)
	e.tusUpload(t, notesID, "photo.txt", "not a note", 100)
	hidden := decodeJSONBody[nodeDTO](t, e.do(t, "POST", "/api/v1/files/"+notesID+"/children", `{"name":".obsidian","kind":"dir"}`, nil))
	e.tusUpload(t, hidden.ID, "workspace.md", "settings", 100)

	if got := titles(e.notes(t, "")); !slices.Equal(got, []string{"Città plans", "Città plans 2", "From the laptop", "Groceries"}) {
		t.Fatalf("list: %q", got)
	}
	if got := titles(e.notes(t, "?notebook=Work")); len(got) != 2 {
		t.Fatalf("notebook Work (with subfolders): %q", got)
	}
	if got := titles(e.notes(t, "?tag=TRAVEL")); !slices.Equal(got, []string{"Città plans"}) {
		t.Fatalf("tag, any case: %q", got)
	}

	// Search ignores accents, matches word starts, ranks titles first, and
	// marks what matched.
	hits := e.notes(t, "?q=citta")
	if len(hits) != 2 {
		t.Fatalf("search citta: %+v", hits)
	}
	if got := titles(e.notes(t, "?q=perche")); !slices.Equal(got, []string{"From the laptop"}) {
		t.Fatalf("search perche: %q", got)
	}
	hits = e.notes(t, "?q=old+tow")
	if len(hits) != 1 || !slices.ContainsFunc(hits[0].Match, func(s segment) bool { return s.Hit && s.Text == "old" }) {
		t.Fatalf("search old tow: %+v", hits)
	}
	if hits := e.notes(t, `?q=%22%29+OR+*`); len(hits) != 0 { // FTS syntax is just text
		t.Fatalf("syntax: %+v", hits)
	}

	ov = decodeJSONBody[notesOverview](t, e.do(t, "GET", "/api/v1/notes/overview", "", nil))
	if ov.FolderID == nil || *ov.FolderID != notesID || ov.Total != 4 || len(ov.Notebooks) != 2 ||
		ov.Notebooks[1].Path != "Work/2026" || ov.Notebooks[1].Count != 2 || len(ov.Tags) != 2 {
		t.Fatalf("overview: %+v", ov)
	}

	// Reading and saving: If-Match is required, and a stale version is a
	// conflict with the current version.
	r = e.do(t, "GET", "/api/v1/notes/"+city.ID, "", nil)
	got := decodeJSONBody[struct {
		Note    noteDTO `json:"note"`
		Content string  `json:"content"`
	}](t, r)
	if !strings.Contains(got.Content, "old town") || r.Header.Get("ETag") != `"1"` {
		t.Fatalf("get: %+v", got)
	}
	md := map[string]string{"Content-Type": "text/markdown; charset=utf-8"}
	if r := e.do(t, "PUT", "/api/v1/notes/"+city.ID+"/content", "new", md); r.StatusCode != 400 {
		t.Fatalf("save without If-Match: %d", r.StatusCode)
	}
	md["If-Match"] = `"1"`
	r = e.do(t, "PUT", "/api/v1/notes/"+city.ID+"/content", "---\ntags: [home]\n---\nNew text about Firenze", md)
	saved := decodeJSONBody[noteDTO](t, r)
	if r.StatusCode != 200 || saved.Version != 2 || !slices.Equal(saved.Tags, []string{"home"}) {
		t.Fatalf("save: %d %+v", r.StatusCode, saved)
	}
	r = e.do(t, "PUT", "/api/v1/notes/"+city.ID+"/content", "lost?", md)
	if ae := decodeError(t, r); r.StatusCode != 409 || ae.Error != "version_conflict" || ae.Params["current_version"] != float64(2) {
		t.Fatalf("stale save: %d %+v", r.StatusCode, ae)
	}
	if got := titles(e.notes(t, "?q=firenze")); !slices.Equal(got, []string{"Città plans"}) {
		t.Fatalf("index after save: %q", got)
	}
	if got := titles(e.notes(t, "?q=old")); len(got) != 0 {
		t.Fatalf("old text still found: %q", got)
	}
	if got := titles(e.notes(t, "?tag=travel")); len(got) != 0 {
		t.Fatalf("old tag still found: %q", got)
	}

	// Renaming a notebook, trashing a note and moving one out of /Notes go
	// through the files API; the index follows.
	work := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/Notes/Work", "", nil))
	if r := e.do(t, "PATCH", "/api/v1/files/"+work.ID, `{"name":"Lavoro"}`, nil); r.StatusCode != 200 {
		t.Fatalf("rename notebook: %d", r.StatusCode)
	}
	if got := e.notes(t, "?q=firenze"); len(got) != 1 || got[0].Path != "Lavoro/2026/Città plans.md" {
		t.Fatalf("after notebook rename: %+v", got)
	}
	groceries := e.notes(t, "?q=groceries")[0]
	if r := e.do(t, "DELETE", "/api/v1/files/"+groceries.ID, "", nil); r.StatusCode != 204 {
		t.Fatalf("trash: %d", r.StatusCode)
	}
	root := e.rootID(t)
	laptop := e.notes(t, "?q=laptop")[0]
	if r := e.do(t, "PATCH", "/api/v1/files/"+laptop.ID, `{"parent_id":"`+root+`"}`, nil); r.StatusCode != 200 {
		t.Fatalf("move out: %d", r.StatusCode)
	}
	if got := titles(e.notes(t, "")); !slices.Equal(got, []string{"Città plans", "Città plans 2"}) {
		t.Fatalf("after trash and move: %q", got)
	}
	if r := e.do(t, "GET", "/api/v1/notes/"+laptop.ID, "", nil); decodeError(t, r).Error != "not_a_note" {
		t.Fatalf("moved out is not a note: %d", r.StatusCode)
	}
	if r := e.do(t, "POST", "/api/v1/trash/"+groceries.ID+"/restore", "", nil); r.StatusCode != 200 {
		t.Fatalf("restore: %d", r.StatusCode)
	}
	if got := titles(e.notes(t, "?q=milk")); !slices.Equal(got, []string{"Groceries"}) {
		t.Fatalf("after restore: %q", got)
	}

	// Empty notebooks are listed too.
	if r := e.do(t, "POST", "/api/v1/notes/notebooks", `{"path":"Recipes"}`, nil); r.StatusCode != 201 {
		t.Fatalf("notebook: %d", r.StatusCode)
	}
	ov = decodeJSONBody[notesOverview](t, e.do(t, "GET", "/api/v1/notes/overview", "", nil))
	if !slices.ContainsFunc(ov.Notebooks, func(n struct {
		Path  string `json:"path"`
		Count int    `json:"count"`
	}) bool {
		return n.Path == "Recipes" && n.Count == 0
	}) {
		t.Fatalf("empty notebook: %+v", ov.Notebooks)
	}

	// Another user sees none of it.
	e.do(t, "POST", "/api/v1/auth/logout", "", nil)
	e.loginAs(t, "bob")
	if got := e.notes(t, "?q=firenze"); len(got) != 0 {
		t.Fatalf("bob sees alice's notes: %+v", got)
	}
	if r := e.do(t, "GET", "/api/v1/notes/"+city.ID, "", nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("bob reads alice's note: %d", r.StatusCode)
	}
}

func TestNoteAttachment(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	note := decodeJSONBody[noteDTO](t, e.do(t, "POST", "/api/v1/notes", `{"notebook":"Trips","title":"Rome","content":"![x](attachments/a.png)"}`, nil))
	trips := decodeJSONBody[nodeDTO](t, e.do(t, "GET", "/api/v1/files?path=/Notes/Trips", "", nil))
	att := decodeJSONBody[nodeDTO](t, e.do(t, "POST", "/api/v1/files/"+trips.ID+"/children", `{"name":"attachments","kind":"dir"}`, nil))
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"
	e.tusUpload(t, att.ID, "a.png", png, 100)
	e.tusUpload(t, att.ID, "page.html", "<script>alert(1)</script>", 100)
	e.tusUpload(t, e.rootID(t), "outside.png", png, 100)

	r := e.do(t, "GET", "/api/v1/notes/"+note.ID+"/attachment?path=attachments/a.png", "", nil)
	if r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(r.Header.Get("Content-Disposition"), "inline") ||
		!strings.Contains(r.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("image: %d %v", r.StatusCode, r.Header)
	}
	for _, p := range []string{"attachments/page.html", "../../outside.png", "/../outside.png", "attachments"} {
		if r := e.do(t, "GET", "/api/v1/notes/"+note.ID+"/attachment?path="+p, "", nil); r.StatusCode != 404 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
	}
}

func TestNoteAddAttachment(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	top := decodeJSONBody[noteDTO](t, e.do(t, "POST", "/api/v1/notes", `{"title":"Inbox","content":""}`, nil))
	trip := decodeJSONBody[noteDTO](t, e.do(t, "POST", "/api/v1/notes", `{"notebook":"Trips","title":"Rome","content":""}`, nil))
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"
	type added struct {
		File nodeDTO `json:"file"`
		Link string  `json:"link"`
		Alt  string  `json:"alt"`
	}
	add := func(id, name, body string) *http.Response {
		return e.do(t, "POST", "/api/v1/notes/"+id+"/attachments?name="+url.QueryEscape(name), body,
			map[string]string{"Content-Type": "application/octet-stream"})
	}
	for _, c := range []struct{ note, name, path, link, alt string }{
		// The extension follows the content; names are made safe for links.
		{trip.ID, "Pasted image.jpeg", "/Notes/Trips/attachments/Pasted image.png", "attachments/Pasted%20image.png", "Pasted image"},
		{trip.ID, "Pasted image.png", "/Notes/Trips/attachments/Pasted image 2.png", "attachments/Pasted%20image%202.png", "Pasted image 2"},
		{trip.ID, "../[x].png", "/Notes/Trips/attachments/-x.png", "attachments/-x.png", "-x"},
		{top.ID, "", "/Notes/attachments/image.png", "attachments/image.png", "image"},
	} {
		r := add(c.note, c.name, png)
		if r.StatusCode != 201 {
			t.Fatalf("%q: %d", c.name, r.StatusCode)
		}
		a := decodeJSONBody[added](t, r)
		if a.File.Path != c.path || a.Link != c.link || a.Alt != c.alt {
			t.Errorf("%q: %+v", c.name, a)
		}
		// The link works through the preview endpoint (clients decode it).
		p, _ := url.PathUnescape(c.link)
		got := e.do(t, "GET", "/api/v1/notes/"+c.note+"/attachment?path="+url.QueryEscape(p), "", nil)
		if got.StatusCode != 200 {
			t.Errorf("%q: preview %d", c.link, got.StatusCode)
		}
	}
	if r := add(trip.ID, "x.png", "<script>alert(1)</script>"); r.StatusCode != 415 || decodeJSONBody[apiError](t, r).Error != "not_an_image" {
		t.Errorf("html: %d", r.StatusCode)
	}
	if r := add(trip.ID, "big.png", png+strings.Repeat("\x00", 25<<20)); r.StatusCode != 413 {
		t.Errorf("too big: %d", r.StatusCode)
	}
	if r := add(e.rootID(t), "x.png", png); r.StatusCode == 201 {
		t.Errorf("not a note: %d", r.StatusCode)
	}
	// Notebooks don't list the attachments folders.
	ov := e.do(t, "GET", "/api/v1/notes/overview", "", nil)
	if b, _ := io.ReadAll(ov.Body); strings.Contains(string(b), `"attachments"`) {
		t.Errorf("overview lists attachments: %s", b)
	}
}

func TestNoteLinks(t *testing.T) {
	e := newTestEnv(t)
	e.loginAs(t, "alice")
	create := func(notebook, title, content string) noteDTO {
		t.Helper()
		return decodeJSONBody[noteDTO](t, e.do(t, "POST", "/api/v1/notes",
			`{"notebook":"`+notebook+`","title":"`+title+`","content":"`+content+`"}`, nil))
	}
	type got struct {
		Note       noteDTO   `json:"note"`
		LinkedFrom []noteDTO `json:"linked_from"`
	}
	get := func(id string) got {
		t.Helper()
		return decodeJSONBody[got](t, e.do(t, "GET", "/api/v1/notes/"+id, "", nil))
	}
	topPlan := create("", "Plan", "Top plan")
	workPlan := create("Work", "Plan", "Work plan")
	ideas := create("Work", "Ideas", `See [[Plan]] and [inbox](../Inbox.md), [[Nowhere]].`)

	g := get(ideas.ID)
	if g.Note.Links == nil || len(*g.Note.Links) != 1 || (*g.Note.Links)[0] != (linkDTO{Key: "name:plan", ID: workPlan.ID, Title: "Plan"}) {
		t.Fatalf("links: %+v", g.Note.Links)
	}
	// The same notebook's Plan is linked; the top one isn't.
	if f := get(workPlan.ID).LinkedFrom; len(f) != 1 || f[0].ID != ideas.ID {
		t.Fatalf("work plan linked from %+v", f)
	}
	if f := get(topPlan.ID).LinkedFrom; len(f) != 0 {
		t.Fatalf("top plan linked from %+v", f)
	}
	// A link to a note that doesn't exist yet works once it does.
	inbox := create("", "Inbox", "")
	if l := *get(ideas.ID).Note.Links; len(l) != 2 || l[1].ID != inbox.ID || l[1].Key != "path:inbox" {
		t.Fatalf("after creating Inbox: %+v", l)
	}
	if f := get(inbox.ID).LinkedFrom; len(f) != 1 || f[0].ID != ideas.ID {
		t.Fatalf("inbox linked from %+v", f)
	}
	// Saving returns the new links.
	r := e.do(t, "PUT", "/api/v1/notes/"+ideas.ID+"/content", "Now [[/Plan]] only",
		map[string]string{"Content-Type": "text/markdown", "If-Match": etag(g.Note.Version)})
	saved := decodeJSONBody[noteDTO](t, r)
	if saved.Links == nil || len(*saved.Links) != 1 || (*saved.Links)[0].ID != topPlan.ID {
		t.Fatalf("saved links: %+v", saved.Links)
	}
	if f := get(workPlan.ID).LinkedFrom; len(f) != 0 {
		t.Fatalf("work plan still linked from %+v", f)
	}
	// Lists don't carry links.
	if b, _ := io.ReadAll(e.do(t, "GET", "/api/v1/notes", "", nil).Body); strings.Contains(string(b), `"links"`) {
		t.Errorf("list has links")
	}
}
