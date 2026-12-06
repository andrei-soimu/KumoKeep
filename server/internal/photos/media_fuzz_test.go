package photos

import (
	"bytes"
	"math"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/andrei-soimu/KumoKeep/server/internal/photos/phototest"
)

// EXIF comes from whoever took or edited the photo: reading it never
// panics, and what's kept is safe to store and show.
func FuzzImageMeta(f *testing.F) {
	f.Add(phototest.JPEG(8, 4, phototest.EXIF{
		Make: "Canon", Model: "Canon EOS R6", Taken: "2021:07:14 18:30:05", Orientation: 6,
		LatRef: "N", Lat: [3]uint32{45, 30, 0}, LonRef: "W", Lon: [3]uint32{9, 15, 0},
	}))
	f.Add(phototest.JPEG(4, 4, phototest.EXIF{Make: "Apple", Model: "iPhone 15", Taken: "9999:12:31 23:59:59"}))
	f.Add(phototest.JPEG(2, 2, phototest.EXIF{}))
	f.Add([]byte("not an image"))
	f.Add([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x08, 'E', 'x', 'i', 'f', 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		m := imageMeta(bytes.NewReader(b))
		if !utf8.ValidString(m.Camera) || utf8.RuneCountInString(m.Camera) > maxCameraRunes {
			t.Fatalf("camera %q", m.Camera)
		}
		for _, r := range m.Camera {
			if unicode.IsControl(r) {
				t.Fatalf("control character in camera %q", m.Camera)
			}
		}
		if !m.Taken.IsZero() {
			if _, err := m.Taken.MarshalJSON(); err != nil {
				t.Fatalf("taken %v can't be sent: %v", m.Taken, err)
			}
		}
		if m.Width < 0 || m.Height < 0 {
			t.Fatalf("size %dx%d", m.Width, m.Height)
		}
		if (m.Lat == nil) != (m.Lon == nil) {
			t.Fatal("half a location")
		}
		if m.Lat != nil && (math.IsNaN(*m.Lat) || math.IsNaN(*m.Lon) || math.Abs(*m.Lat) > 90 || math.Abs(*m.Lon) > 180) {
			t.Fatalf("location %v %v", *m.Lat, *m.Lon)
		}
	})
}
