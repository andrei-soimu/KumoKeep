package locale

import "testing"

func TestFromAcceptLanguage(t *testing.T) {
	for header, want := range map[string]string{
		"":                           "en",
		"it":                         "it",
		"it-IT,it;q=0.9,en;q=0.8":    "it",
		"it-CH":                      "it",
		"en-GB,en;q=0.9":             "en",
		"de-DE,de;q=0.9":             "en",
		"de-DE,de;q=0.9,it;q=0.5":    "it",
		"fr;q=0.9,en;q=0.8,it;q=0.7": "en",
		"garbage;;;":                 "en",
	} {
		if got := FromAcceptLanguage(header); got != want {
			t.Errorf("FromAcceptLanguage(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestValid(t *testing.T) {
	if !Valid("en") || !Valid("it") || Valid("de") || Valid("") || Valid("it-IT") {
		t.Fatal("Valid gives wrong results")
	}
}
