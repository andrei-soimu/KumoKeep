package httpserver

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

// Upload-Metadata is a client header: parsing never panics, and every value
// that comes back was valid base64.
func FuzzTusMetadata(f *testing.F) {
	for _, s := range []string{
		"", "filename " + base64.StdEncoding.EncodeToString([]byte("a.txt")), "filename", "a b,c d", ",,, ,",
		"name !!!", "k " + base64.StdEncoding.EncodeToString([]byte("x")) + ", parent_id " + base64.StdEncoding.EncodeToString([]byte("id")),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		meta, err := parseTusMetadata(h)
		if err != nil {
			return
		}
		for k, v := range meta {
			for _, pair := range strings.Split(h, ",") {
				key, val, _ := strings.Cut(strings.TrimSpace(pair), " ")
				if key == k {
					if b, err := base64.StdEncoding.DecodeString(val); err != nil {
						t.Fatalf("%q: %q isn't base64", k, val)
					} else if string(b) == v {
						goto ok
					}
				}
			}
			t.Fatalf("%q = %q doesn't come from the header %q", k, v, h)
		ok:
		}
	})
}

// If-Match: only a positive version, or nothing, gets through.
func FuzzIfMatch(f *testing.F) {
	for _, s := range []string{"", `"3"`, `W/"3"`, "3", `"0"`, `"-1"`, `"9223372036854775808"`, `""`, " \"7\" "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		r, _ := http.NewRequest("PATCH", "/", nil)
		r.Header.Set("If-Match", h)
		v, err := ifMatchVersion(r)
		if err == nil && v < 0 || err != nil && v != 0 {
			t.Fatalf("%q -> %d, %v", h, v, err)
		}
		if strings.TrimSpace(h) != "" && err == nil && v == 0 {
			t.Fatalf("%q read as absent", h)
		}
	})
}
