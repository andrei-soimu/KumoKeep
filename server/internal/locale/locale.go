// Package locale defines the languages KumoKeep supports and picks one for a request.
package locale

import (
	"golang.org/x/text/language"
)

// Default is the source language and the fallback.
const Default = "en"

// supported lists the UI languages. The first entry is the fallback.
// Adding a language: add it here and add a catalog to each client.
var supported = []language.Tag{language.English, language.Italian}

var matcher = language.NewMatcher(supported)

// Codes returns the supported language codes, e.g. ["en", "it"].
func Codes() []string {
	out := make([]string, len(supported))
	for i, t := range supported {
		out[i] = t.String()
	}
	return out
}

// Valid reports whether code is a supported language code.
func Valid(code string) bool {
	for _, t := range supported {
		if t.String() == code {
			return true
		}
	}
	return false
}

// FromAcceptLanguage returns the best supported language for an
// Accept-Language header, or Default if nothing matches.
func FromAcceptLanguage(header string) string {
	tags, _, err := language.ParseAcceptLanguage(header)
	if err != nil || len(tags) == 0 {
		return Default
	}
	_, idx, conf := matcher.Match(tags...)
	if conf == language.No {
		return Default
	}
	return supported[idx].String()
}
