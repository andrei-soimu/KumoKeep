package vault

import (
	"encoding/json"
	"testing"
)

// Items come from the apps as JSON objects: parsing never panics, and an
// accepted item has a known type and something to show.
func FuzzParseCipher(f *testing.F) {
	for _, s := range []string{
		`{"type":1,"name":"2.a|b|c","login":{"username":"2.a|b|c","uris":[{"uri":"2.a|b|c"}]}}`,
		`{"Type":2,"Name":"x","SecureNote":{"type":0}}`,
		`{"cipher":{"type":3,"name":"x","card":{}},"collectionIds":["c1"]}`,
		`{"type":99,"name":"x"}`, `{"type":1}`, `{"type":1,"data":"{}"}`, `{"":1,"type":"1"}`,
		`{"type":1,"name":"x","folderId":5,"favorite":"yes","attachments2":{"a":{"fileName":"f"}}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		var raw map[string]json.RawMessage
		if json.Unmarshal(b, &raw) != nil {
			return
		}
		in, err := wrappedCipher(raw)
		if err != nil {
			return
		}
		if typeKeys[in.Type] == "" {
			t.Fatalf("accepted unknown type %d", in.Type)
		}
		if _, err := encodeData(in.Data); err != nil {
			t.Fatalf("accepted item can't be stored: %v", err)
		}
	})
}

func FuzzLegacyURI(f *testing.F) {
	for _, s := range []string{`{"uris":[{"uri":"2.a|b|c"}]}`, `{"uri":"x"}`, `null`, `{"uris":5}`, `[]`, `{`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		out := withLegacyURI(json.RawMessage(b))
		if json.Valid(b) && !json.Valid(out) {
			t.Fatalf("%s -> invalid JSON %s", b, out)
		}
	})
}
