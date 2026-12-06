package notes

import (
	"bytes"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// parsed is what the index keeps from a note's Markdown.
type parsed struct {
	Title   string   // front matter "title", else the file name without .md
	Tags    []string // front matter "tags": a list, or a string split on commas/spaces
	Body    string   // the Markdown after the front matter
	Text    string   // Body as plain text, code included, for search
	Snippet string   // the start of the body as plain text, code left out, for lists
}

const snippetRunes = 180

// parse reads a note. Invalid front matter is treated as ordinary text, so a
// note never fails to index.
func parse(name string, content []byte) parsed {
	content = bytes.TrimPrefix(content, []byte("\ufeff"))
	p := parsed{Title: strings.TrimSuffix(name, extOf(name))}
	body := content
	if meta, rest, ok := frontMatter(content); ok {
		var fm struct {
			Title any `yaml:"title"`
			Tags  any `yaml:"tags"`
		}
		if yaml.Unmarshal(meta, &fm) == nil {
			body = rest
			if t, ok := fm.Title.(string); ok && strings.TrimSpace(t) != "" {
				p.Title = strings.TrimSpace(t)
			}
			p.Tags = tagList(fm.Tags)
		}
	}
	if !utf8.Valid(body) {
		body = bytes.ToValidUTF8(body, []byte("�"))
	}
	p.Body = string(body)
	p.Text = plainText(p.Body, true, 0)
	p.Snippet = plainText(p.Body, false, snippetRunes)
	return p
}

// extOf returns the ".md" extension as written in name.
func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[i:]
	}
	return ""
}

// frontMatter splits "---\n<yaml>\n---\n<body>".
func frontMatter(b []byte) (meta, rest []byte, ok bool) {
	first, after, found := bytes.Cut(b, []byte("\n"))
	if !found || string(bytes.TrimRight(first, " \r")) != "---" {
		return nil, b, false
	}
	start := len(b) - len(after)
	for i := start; i < len(b); {
		line, _, _ := bytes.Cut(b[i:], []byte("\n"))
		end := i + len(line) + 1
		if t := string(bytes.TrimRight(line, " \r")); t == "---" || t == "..." {
			if end > len(b) {
				end = len(b)
			}
			return b[start:i], b[end:], true
		}
		i = end
	}
	return nil, b, false
}

const maxTags = 50

func tagList(v any) []string {
	var raw []string
	switch t := v.(type) {
	case string:
		raw = strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' })
	case []any:
		for _, x := range t {
			if s, ok := x.(string); ok {
				raw = append(raw, s)
			}
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range raw {
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "#"))
		if s == "" || utf8.RuneCountInString(s) > 64 || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
		if len(out) == maxTags {
			break
		}
	}
	return out
}

var (
	reImage    = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	reLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reWikiText = regexp.MustCompile(`(!?)\[\[(?:[^\[\]|\n]*\|)?([^\[\]|\n]*)\]\]`)
	reEmphasis = regexp.MustCompile("[*_~`]+")
	reLead     = regexp.MustCompile(`^\s*(#{1,6}\s+|>\s*|[-*+]\s+(\[[ xX]\]\s+)?|\d+[.)]\s+)`)
	reSpace    = regexp.MustCompile(`\s+`)
)

// plainText turns Markdown into plain text on one line: marks removed,
// HTML-only lines and rules skipped, code blocks kept as is or left out.
// With limit > 0 it stops after about that many characters, adding "…".
// tableCells is a Markdown table row's cells, separated by spaces.
func tableCells(row string) string {
	cells := strings.Split(strings.Trim(row, "| "), "|")
	out := cells[:0]
	for _, c := range cells {
		if c = strings.TrimSpace(c); c != "" {
			out = append(out, c)
		}
	}
	return strings.Join(out, " ")
}

func plainText(body string, code bool, limit int) string {
	var b strings.Builder
	inCode := false
	for line := range strings.SplitSeq(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inCode = !inCode
			continue
		}
		if inCode && !code {
			continue
		}
		if t == "" {
			continue
		}
		if !inCode {
			if strings.HasPrefix(t, "<") || strings.Trim(t, "-=*_ ") == "" {
				continue
			}
			if strings.HasPrefix(t, "|") {
				// A table row: its cells' text. The |---|---| row has none.
				if strings.Trim(t, "|-: ") == "" {
					continue
				}
				t = tableCells(t)
			}
			t = reLead.ReplaceAllString(t, "")
			t = reImage.ReplaceAllString(t, "")
			// [[Plan|the plan]] reads "the plan"; ![[photo.png]] embeds go.
			t = reWikiText.ReplaceAllStringFunc(t, func(m string) string {
				if strings.HasPrefix(m, "!") {
					return ""
				}
				return reWikiText.FindStringSubmatch(m)[2]
			})
			t = reLink.ReplaceAllString(t, "$1")
			t = reEmphasis.ReplaceAllString(t, "")
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(t)
		if limit > 0 && utf8.RuneCountInString(b.String()) > limit {
			break
		}
	}
	s := strings.TrimSpace(reSpace.ReplaceAllString(b.String(), " "))
	if r := []rune(s); limit > 0 && len(r) > limit {
		s = strings.TrimRight(string(r[:limit]), " ") + "…"
	}
	return s
}
