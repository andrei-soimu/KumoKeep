package photos

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrei-soimu/KumoKeep/server/internal/photos/phototest"
)

func TestImageMeta(t *testing.T) {
	b := phototest.JPEG(64, 32, phototest.EXIF{
		Make: "Canon", Model: "Canon EOS R6", Taken: "2021:07:14 18:30:05", Orientation: 6,
		LatRef: "N", Lat: [3]uint32{45, 30, 0}, LonRef: "W", Lon: [3]uint32{9, 15, 0},
	})
	m := imageMeta(bytes.NewReader(b))
	if want := time.Date(2021, 7, 14, 18, 30, 5, 0, time.UTC); !m.Taken.Equal(want) {
		t.Errorf("taken %v", m.Taken)
	}
	if m.Camera != "Canon EOS R6" {
		t.Errorf("camera %q", m.Camera)
	}
	if m.Lat == nil || *m.Lat != 45.5 || *m.Lon != -9.25 {
		t.Errorf("gps %v %v", m.Lat, m.Lon)
	}

	// No EXIF at all, or garbage: empty, no error.
	if m := imageMeta(bytes.NewReader([]byte("not an image"))); !m.Taken.IsZero() || m.Camera != "" {
		t.Errorf("garbage: %+v", m)
	}
}

func TestCamera(t *testing.T) {
	for _, c := range [][3]string{
		{"Apple", "iPhone 15", "Apple iPhone 15"},
		{"Canon", "Canon EOS R6", "Canon EOS R6"},
		{"", "X100V", "X100V"},
		{"FUJIFILM", "", "FUJIFILM"},
	} {
		if got := camera(c[0], c[1]); got != c[2] {
			t.Errorf("%q %q: %q", c[0], c[1], got)
		}
	}
}

func TestMediaOf(t *testing.T) {
	for name, want := range map[string]string{
		"a.JPG": "image", "b.heic": "image", "c.mov": "video", "d.mp4": "video", "e.txt": "", "f": "", "g.svg": "",
	} {
		kind, _, ok := mediaOf(name)
		if (want == "") == ok || kind != want {
			t.Errorf("%s: %q %v", name, kind, ok)
		}
	}
}

// The Go fallback rotates by EXIF orientation and fits the box.
func TestGoThumbnails(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.jpg")
	os.WriteFile(src, phototest.JPEG(800, 400, phototest.EXIF{Orientation: 6}), 0o600)
	f, _ := os.Open(src)
	defer f.Close()
	if err := goThumbnails(f, dir); err != nil {
		t.Fatal(err)
	}
	s, _ := os.Open(filepath.Join(dir, "s.jpg"))
	defer s.Close()
	w, h := imageSize(s)
	if w != 200 || h != 400 { // 800×400 turned sideways, then fit in 400×400
		t.Errorf("s: %dx%d", w, h)
	}

	bad := filepath.Join(dir, "bad.jpg")
	os.WriteFile(bad, []byte("\xff\xd8 broken"), 0o600)
	g, _ := os.Open(bad)
	defer g.Close()
	if err := goThumbnails(g, dir); err != errNoThumbnail {
		t.Errorf("broken: %v", err)
	}
}

func TestCursor(t *testing.T) {
	p := Photo{ID: "abc", Taken: time.UnixMilli(1234)}
	ms, id, err := decodeCursor(encodeCursor(p))
	if err != nil || ms != 1234 || id != "abc" {
		t.Errorf("%d %s %v", ms, id, err)
	}
	for _, bad := range []string{"", "x", "12", "x.y", ".abc"} {
		if _, _, err := decodeCursor(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
