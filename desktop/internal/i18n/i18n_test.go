package i18n

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

var placeholder = regexp.MustCompile(`\{\{\s*\.(\w+)\s*\}\}`)

// flatten turns a catalog into id → all its texts (plural forms joined).
func flatten(t *testing.T, lang string) map[string]string {
	t.Helper()
	b, err := catalogs.ReadFile(lang + ".toml")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := toml.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, v := range raw {
		switch v := v.(type) {
		case string:
			out[k] = v
		case map[string]any:
			var forms []string
			for f, s := range v {
				if f != "one" && f != "other" && f != "many" {
					t.Errorf("%s: %s has key %q (a plain key after a [table] lands inside it)", lang, k, f)
				}
				forms = append(forms, s.(string))
			}
			out[k] = strings.Join(forms, " ")
		}
	}
	return out
}

func names(s string) string {
	set := map[string]bool{}
	for _, m := range placeholder.FindAllStringSubmatch(s, -1) {
		set[m[1]] = true
	}
	var out []string
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// TestCatalogs: every language has the same keys and placeholders as
// English, and every key the code uses exists.
func TestCatalogs(t *testing.T) {
	en := flatten(t, "en")
	for _, lang := range Supported[1:] {
		other := flatten(t, lang)
		for k, v := range en {
			o, ok := other[k]
			if !ok || strings.TrimSpace(o) == "" {
				t.Errorf("%s: missing %s", lang, k)
				continue
			}
			if names(v) != names(o) {
				t.Errorf("%s: %s placeholders %q, English has %q", lang, k, names(o), names(v))
			}
		}
		for k := range other {
			if _, ok := en[k]; !ok {
				t.Errorf("%s: %s isn't in English", lang, k)
			}
		}
	}

	used := regexp.MustCompile(`i18n\.T\("([a-z_]+)"`)
	files, _ := filepath.Glob("../../cmd/*/*.go")
	if len(files) == 0 {
		t.Fatal("no sources found")
	}
	for _, f := range files {
		src, _ := os.ReadFile(f)
		for _, m := range used.FindAllStringSubmatch(string(src), -1) {
			if _, ok := en[m[1]]; !ok {
				t.Errorf("%s uses %s, which isn't in the catalog", f, m[1])
			}
		}
	}
}

func TestTranslate(t *testing.T) {
	defer SetLanguage("en")
	SetLanguage("it")
	if got := T("ago_minutes", map[string]any{"Count": 1}); got != "1 minuto fa" {
		t.Errorf("singular: %q", got)
	}
	if got := T("ago_minutes", map[string]any{"Count": 5}); got != "5 minuti fa" {
		t.Errorf("plural: %q", got)
	}
	if got := T("status_synced", map[string]any{"When": "ora"}); got != "Sincronizzata ora" {
		t.Errorf("%q", got)
	}
	SetLanguage("en")
	if got := T("result_conflicts", map[string]any{"Count": 2}); got != "2 conflicts: both versions kept" {
		t.Errorf("%q", got)
	}
}

func TestFromEnv(t *testing.T) {
	for _, c := range []struct{ language, lcall, lang, want string }{
		{"", "", "it_IT.UTF-8", "it"},
		{"", "en_US.UTF-8", "it_IT.UTF-8", "en"},
		{"it:en", "", "en_US.UTF-8", "it"},
		{"", "", "de_DE.UTF-8", "en"},
		{"", "C", "", "en"},
	} {
		t.Setenv("LANGUAGE", c.language)
		t.Setenv("LC_ALL", c.lcall)
		t.Setenv("LC_MESSAGES", "")
		t.Setenv("LANG", c.lang)
		if got := FromEnv(); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
}
