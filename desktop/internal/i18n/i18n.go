// Package i18n translates the sync client's messages (CLI, browser page,
// notifications) with go-i18n. Catalogs are embedded TOML files; the
// language comes from LANGUAGE, LC_ALL, LC_MESSAGES or LANG.
package i18n

import (
	"embed"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	goi18n "github.com/nicksnyder/go-i18n/v2/i18n"
	"golang.org/x/text/language"
)

//go:embed *.toml
var catalogs embed.FS

// Supported languages; English is the fallback.
var Supported = []string{"en", "it"}

var loc *goi18n.Localizer

func init() { SetLanguage(FromEnv()) }

// FromEnv picks the language like gettext does.
func FromEnv() string {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		for _, v := range strings.Split(os.Getenv(k), ":") {
			if v == "" || v == "C" || v == "POSIX" {
				continue
			}
			tag := strings.ToLower(strings.FieldsFunc(v, func(r rune) bool { return r == '_' || r == '.' || r == '@' || r == '-' })[0])
			for _, s := range Supported {
				if tag == s {
					return s
				}
			}
		}
	}
	return "en"
}

// SetLanguage switches the language (used by tests).
func SetLanguage(lang string) {
	b := goi18n.NewBundle(language.English)
	b.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	for _, s := range Supported {
		if _, err := b.LoadMessageFileFS(catalogs, s+".toml"); err != nil {
			panic(err)
		}
	}
	loc = goi18n.NewLocalizer(b, lang, "en")
}

// T translates a message. data holds the {{.Name}} placeholders; a "Count"
// entry selects the plural form.
func T(id string, data ...map[string]any) string {
	cfg := &goi18n.LocalizeConfig{MessageID: id}
	if len(data) > 0 {
		cfg.TemplateData = data[0]
		if n, ok := data[0]["Count"]; ok {
			cfg.PluralCount = n
		}
	}
	s, err := loc.Localize(cfg)
	if err != nil {
		return id
	}
	return s
}
