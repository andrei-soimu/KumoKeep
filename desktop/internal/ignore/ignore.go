// Package ignore decides which paths a folder pair skips: built-in defaults
// plus an optional .kumokeepignore file at the pair's root, in gitignore
// syntax (comments, !negation, trailing / for folders, leading or inner / to
// anchor, *, ?, [...] and **). The last matching rule wins.
package ignore

import (
	"bufio"
	"io"
	"regexp"
	"strings"
)

// File is the per-pair ignore file. It is synced like any other file, so
// every device shares the rules.
const File = ".kumokeepignore"

// TempPrefix starts the names of the client's temporary download files.
const TempPrefix = ".kumokeep-"

// Defaults: partial downloads, editor swap and lock files, git metadata,
// the client's own temporary files and trash folders at a mount's top.
var Defaults = []string{"*.part", "*.swp", "*~", ".~lock.*", ".git/", TempPrefix + "*", ".Trash-*/", ".Trash/"}

type rule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

type Matcher struct{ rules []rule }

// New builds a matcher from the defaults and the given extra rules (the
// ignore file's content; may be nil).
func New(extra io.Reader) *Matcher {
	m := &Matcher{}
	for _, p := range Defaults {
		m.add(p)
	}
	if extra != nil {
		sc := bufio.NewScanner(extra)
		for sc.Scan() {
			m.add(sc.Text())
		}
	}
	return m
}

func (m *Matcher) add(line string) {
	line = strings.TrimRight(line, " \t\r")
	if line == "" || strings.HasPrefix(line, "#") {
		return
	}
	r := rule{}
	if strings.HasPrefix(line, "!") {
		r.negate, line = true, line[1:]
	} else if strings.HasPrefix(line, `\`) {
		line = line[1:] // \# or \!
	}
	if strings.HasSuffix(line, "/") {
		r.dirOnly, line = true, strings.TrimRight(line, "/")
	}
	if line == "" {
		return
	}
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	expr := translate(line)
	if anchored {
		expr = "^" + expr + "$"
	} else {
		expr = "^(?:.*/)?" + expr + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return // a malformed pattern matches nothing
	}
	r.re = re
	m.rules = append(m.rules, r)
}

func translate(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			end := strings.IndexByte(p[i+1:], ']')
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			class := p[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += end + 1
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1])) // a byte: string(c) would re-encode it as a rune
		}
	}
	return b.String()
}

// Match reports whether rel (relative to the pair, '/'-separated) is
// ignored by a rule on the path itself, not counting its folders.
func (m *Matcher) Match(rel string, isDir bool) bool {
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(rel) {
			ignored = !r.negate
		}
	}
	return ignored
}

// Ignored reports whether rel or any folder above it is ignored.
func (m *Matcher) Ignored(rel string, isDir bool) bool {
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' && m.Match(rel[:i], true) {
			return true
		}
	}
	return m.Match(rel, isDir)
}
