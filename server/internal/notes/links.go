package notes

import (
	"cmp"
	"context"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Links between notes (docs/ARCHITECTURE.md#notes). A note links to another
// with a wiki link, [[Plan]], [[Plan|the plan]], [[Plan#Heading]] or
// [[Work/Plan]], or a relative Markdown link to its file, [the plan](Plan.md).
//
// Every client reduces a link to a key and resolves keys the same way
// (web/src/lib/notelinks.ts, mobile/lib/notes/links.dart):
//
//   - "path:work/plan": a path from the top of Notes, lower case, without
//     the extension. Wiki links with a "/" and Markdown links (relative to
//     the linking note's notebook, or to Notes if they start with "/").
//   - "name:plan": other wiki links. The note whose title or file name is
//     that, case ignored; with several, the one in the linking note's
//     notebook, else the one nearest the top, else the first by path.

var (
	reWikiLink = regexp.MustCompile(`(!?)\[\[([^\[\]\n]+?)\]\]`)
	reMdLink   = regexp.MustCompile(`(!?)\[[^\]\n]*\]\(\s*(?:<([^>\n]+)>|([^)\s]+))(?:\s+"[^"\n]*")?\s*\)`)
	reCodeSpan = regexp.MustCompile("`+[^`\n]*`+")
	reScheme   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

// withoutExt drops a note extension (.md, .markdown).
func withoutExt(p string) string {
	if IsNoteName(p) {
		return strings.TrimSuffix(p, extOf(p))
	}
	return p
}

// WikiKey is the key of a wiki link's target ("Plan", "Work/Plan#Goals").
func WikiKey(target string) string {
	target, _, _ = strings.Cut(target, "#")
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if strings.Contains(target, "/") {
		p := path.Clean("/" + target)
		if p == "/" {
			return ""
		}
		return "path:" + strings.ToLower(withoutExt(strings.TrimPrefix(p, "/")))
	}
	return "name:" + strings.ToLower(withoutExt(target))
}

// HrefKey is the key of a Markdown link from the note at rel ("Work/Plan.md"),
// or "" if it doesn't point to a note.
func HrefKey(href, rel string) string {
	if href == "" || reScheme.MatchString(href) || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "//") {
		return ""
	}
	href, _, _ = strings.Cut(href, "#")
	href, _, _ = strings.Cut(href, "?")
	if dec, err := url.PathUnescape(href); err == nil {
		href = dec
	}
	if !IsNoteName(href) {
		return ""
	}
	var p string
	if strings.HasPrefix(href, "/") {
		p = path.Clean(href)[1:]
	} else {
		p = path.Join(path.Dir(rel), href) // cleaned
	}
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "" // outside Notes
	}
	return "path:" + strings.ToLower(withoutExt(p))
}

// linkKeys are the keys of the links in a note's body (code left out), each
// once, in order.
func linkKeys(body, rel string) []string {
	var keys []string
	seen := map[string]bool{}
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	inCode := false
	for line := range strings.SplitSeq(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inCode = !inCode
			continue
		}
		if inCode || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		line = reCodeSpan.ReplaceAllString(line, "")
		for _, m := range reWikiLink.FindAllStringSubmatch(line, -1) {
			if m[1] == "" { // ![[embeds]] are images
				target, _, _ := strings.Cut(m[2], "|")
				add(WikiKey(target))
			}
		}
		for _, m := range reMdLink.FindAllStringSubmatch(line, -1) {
			if m[1] == "" {
				add(HrefKey(m[2]+m[3], rel))
			}
		}
	}
	return keys
}

// noteRef is what resolving needs to know about a note.
type noteRef struct {
	Note
	pathKey string // lower path without extension
	base    string // lower file name without extension
	title   string // lower title
}

func refOf(n Note) noteRef {
	p := strings.ToLower(withoutExt(n.Path))
	return noteRef{Note: n, pathKey: p, base: path.Base(p), title: strings.ToLower(n.Title)}
}

// resolve finds the note a key points to from a note in notebook.
func resolve(key, notebook string, all []noteRef) (noteRef, bool) {
	kind, k, _ := strings.Cut(key, ":")
	if kind == "path" {
		for _, n := range all {
			if n.pathKey == k {
				return n, true
			}
		}
		return noteRef{}, false
	}
	var best *noteRef
	rank := func(n *noteRef) (int, int, string) {
		same := 1
		if strings.EqualFold(n.Notebook, notebook) {
			same = 0
		}
		return same, strings.Count(n.Path, "/"), n.Path
	}
	for i := range all {
		n := &all[i]
		if n.title != k && n.base != k {
			continue
		}
		if best == nil {
			best = n
			continue
		}
		a1, a2, a3 := rank(n)
		b1, b2, b3 := rank(best)
		if cmp.Or(cmp.Compare(a1, b1), cmp.Compare(a2, b2), cmp.Compare(a3, b3)) < 0 {
			best = n
		}
	}
	if best == nil {
		return noteRef{}, false
	}
	return *best, true
}

// keysFor are the keys that may point to a note.
func keysFor(n noteRef) []string {
	keys := []string{"path:" + n.pathKey, "name:" + n.base}
	if n.title != n.base {
		keys = append(keys, "name:"+n.title)
	}
	return keys
}

func (s *Service) refs(ctx context.Context, userID string) ([]noteRef, error) {
	all, err := s.List(ctx, userID, ListOptions{})
	if err != nil {
		return nil, err
	}
	refs := make([]noteRef, len(all))
	for i, n := range all {
		refs[i] = refOf(n)
	}
	return refs, nil
}

// Link is a link in a note and the note it points to.
type Link struct {
	Key  string
	Note Note
}

// Links resolves the links in a note's content (the note at rel).
func (s *Service) Links(ctx context.Context, userID, rel string, content []byte) ([]Link, error) {
	keys := linkKeys(parse(path.Base(rel), content).Body, rel)
	if len(keys) == 0 {
		return []Link{}, nil
	}
	all, err := s.refs(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []Link{}
	for _, k := range keys {
		if n, ok := resolve(k, notebookOf(rel), all); ok {
			out = append(out, Link{Key: k, Note: n.Note})
		}
	}
	return out, nil
}

// LinkedFrom lists the notes that link to a note, newest first.
func (s *Service) LinkedFrom(ctx context.Context, userID string, target Note) ([]Note, error) {
	all, err := s.refs(ctx, userID)
	if err != nil {
		return nil, err
	}
	t := refOf(target)
	keys := keysFor(t)
	q := `SELECT DISTINCT node_id, target FROM note_links WHERE user_id = ? AND target IN (?` + strings.Repeat(",?", len(keys)-1) + `)`
	args := []any{userID}
	for _, k := range keys {
		args = append(args, k)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[string]noteRef, len(all))
	for _, n := range all {
		byID[n.ID] = n
	}
	found := map[string]bool{}
	for rows.Next() {
		var src, key string
		if err := rows.Scan(&src, &key); err != nil {
			return nil, err
		}
		from, ok := byID[src]
		if !ok || src == target.ID || found[src] {
			continue
		}
		// A name can mean another note with the same title from there.
		if n, ok := resolve(key, from.Notebook, all); ok && n.ID == target.ID {
			found[src] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Note{}
	for _, n := range all { // List's order: newest first
		if found[n.ID] {
			out = append(out, n.Note)
		}
	}
	slices.SortStableFunc(out, func(a, b Note) int { return cmp.Compare(b.MtimeMs, a.MtimeMs) })
	return out, nil
}
