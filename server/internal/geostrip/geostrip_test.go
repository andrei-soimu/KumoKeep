package geostrip

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/evanoberholster/imagemeta"
	_ "golang.org/x/image/webp"
)

// The fixtures: a 64×48 photo taken 2026-05-01 10:20:30, rotated 90°, at
// 41°53'24"N 12°29'32"E (EXIF), with XMP saying the same, the city and the
// country (testdata/gps.jpg; the others converted from it with ImageMagick),
// and two 1-second videos made by ffmpeg with a location.

func strip(t *testing.T, b []byte) []byte {
	t.Helper()
	ps := Patches(bytes.NewReader(b), int64(len(b)))
	if len(ps) == 0 {
		t.Fatal("no patches")
	}
	out, err := io.ReadAll(NewReader(bytes.NewReader(b), ps))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(b) {
		t.Fatalf("size changed: %d → %d", len(b), len(out))
	}
	return out
}

// latitude is the GPSLatitude rationals 41/1 53/1 24/1 as stored.
func latitude(bo binary.AppendByteOrder) []byte {
	var b []byte
	for _, v := range []uint32{41, 1, 53, 1, 24, 1} {
		b = bo.AppendUint32(b, v)
	}
	return b
}

func hasLatitude(b []byte) bool {
	return bytes.Contains(b, latitude(binary.BigEndian)) || bytes.Contains(b, latitude(binary.LittleEndian))
}

func TestImages(t *testing.T) {
	for _, c := range []struct {
		ext      string
		meta     bool // imagemeta reads it
		decode   bool // the standard decoders read it
		xmpCount int
	}{
		{"jpg", true, true, 1},
		{"png", false, true, 1},
		{"webp", true, true, 1},
		{"heic", false, false, 1},
		{"avif", false, false, 1},
		{"tif", true, false, 0},
	} {
		t.Run(c.ext, func(t *testing.T) {
			in, err := os.ReadFile("testdata/gps." + c.ext)
			if err != nil {
				t.Fatal(err)
			}
			if !hasLatitude(in) {
				t.Fatal("fixture has no GPS")
			}
			out := strip(t, in)
			if hasLatitude(out) {
				t.Error("GPS latitude still there")
			}
			for _, s := range []string{"41,53.4N", "12,29.5333E", "Rome", "Italy"} {
				if bytes.Contains(out, []byte(s)) {
					t.Errorf("%q still there", s)
				}
			}
			// The rest stays: the date, other XMP, the image.
			if !bytes.Contains(out, []byte("2026:05:01 10:20:30")) {
				t.Error("date taken lost")
			}
			if got := bytes.Count(out, []byte("KumoKeep test")); got != c.xmpCount {
				t.Errorf("other XMP: %d", got)
			}
			if c.meta {
				ex, err := imagemeta.Decode(bytes.NewReader(out))
				if err != nil {
					t.Fatal(err)
				}
				if ex.GPS.Latitude() != 0 || ex.GPS.Longitude() != 0 {
					t.Errorf("GPS read: %v %v", ex.GPS.Latitude(), ex.GPS.Longitude())
				}
				if d := ex.SelectedDate(); d.Year() != 2026 || ex.IFD0.Orientation != 6 {
					t.Errorf("date %v, orientation %v", d, ex.IFD0.Orientation)
				}
			}
			if c.decode {
				// PNG checks chunk CRCs.
				img, _, err := image.Decode(bytes.NewReader(out))
				if err != nil {
					t.Fatal(err)
				}
				if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 48 {
					t.Errorf("size %v", b)
				}
			}
		})
	}
}

func TestVideos(t *testing.T) {
	for _, ext := range []string{"mp4", "mov"} {
		t.Run(ext, func(t *testing.T) {
			in, err := os.ReadFile("testdata/gps." + ext)
			if err != nil {
				t.Fatal(err)
			}
			// ffmpeg writes a loci box (binary) for MP4, a QuickTime key for MOV.
			marker := map[string]string{"mp4": "loci", "mov": "+41.8902+012.4923"}[ext]
			if !bytes.Contains(in, []byte(marker)) {
				t.Fatal("fixture has no location")
			}
			out := strip(t, in)
			if bytes.Contains(out, []byte(marker)) || bytes.Contains(out, []byte("earth")) {
				t.Error("location still there")
			}
			// Other metadata and the boxes around it stay readable.
			if !bytes.Contains(out, []byte("Lavf")) {
				t.Error("encoder tag lost")
			}
			if ext == "mov" && !bytes.Contains(out, []byte("Apple")) {
				t.Error("make lost")
			}
			f := &file{r: bytes.NewReader(out), size: int64(len(out))}
			var types []string
			for _, b := range f.children(0, int64(len(out))) {
				types = append(types, b.typ)
			}
			if got := strings.Join(types, " "); !strings.Contains(got, "moov") || !strings.Contains(got, "mdat") {
				t.Errorf("top-level boxes: %s", got)
			}
		})
	}
}

func TestNothingToDo(t *testing.T) {
	for _, b := range [][]byte{
		nil,
		[]byte("hello"),
		{0xFF, 0xD8, 0xFF, 0xD9},
		[]byte("\x89PNG\r\n\x1a\n"),
		[]byte("RIFF\x04\x00\x00\x00WEBP"),
		[]byte("II*\x00\xff\xff\xff\xff"),
		[]byte("\x00\x00\x00\x08ftyp"),
	} {
		if ps := Patches(bytes.NewReader(b), int64(len(b))); len(ps) != 0 {
			t.Errorf("%q: %v", b, ps)
		}
	}
}

// Reading in small pieces and after seeks gives the same bytes.
func TestReaderSeek(t *testing.T) {
	in, _ := os.ReadFile("testdata/gps.jpg")
	want := strip(t, in)
	r := NewReader(bytes.NewReader(in), Patches(bytes.NewReader(in), int64(len(in))))
	for _, start := range []int64{0, 1, 20, 100, 700, int64(len(in)) - 3} {
		if _, err := r.Seek(start, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		var got []byte
		buf := make([]byte, 7)
		for {
			n, err := r.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				break
			}
		}
		if !bytes.Equal(got, want[start:]) {
			t.Errorf("from %d: differs", start)
		}
	}
}

func FuzzPatches(f *testing.F) {
	for _, ext := range []string{"jpg", "png", "webp", "heic", "avif", "tif", "mp4", "mov"} {
		b, _ := os.ReadFile("testdata/gps." + ext)
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, p := range Patches(bytes.NewReader(b), int64(len(b))) {
			if p.Off < 0 || p.Off+int64(len(p.Data)) > int64(len(b)) {
				t.Fatalf("patch outside the file: %d+%d of %d", p.Off, len(p.Data), len(b))
			}
		}
	})
}
