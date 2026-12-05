// Package phototest makes small JPEGs with EXIF metadata for tests. Only
// tests import it.
package phototest

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
)

// EXIF is what JPEG writes into the image's metadata. Zero fields are left out.
type EXIF struct {
	Make, Model string
	Taken       string // "2006:01:02 15:04:05"
	Orientation uint16
	Lat, Lon    [3]uint32 // degrees, minutes, seconds (whole numbers)
	LatRef      string    // "N" or "S"
	LonRef      string    // "E" or "W"
}

// JPEG returns a w×h JPEG (a diagonal gradient) with the given EXIF.
func JPEG(w, h int, ex EXIF) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(255 * x / w), uint8(255 * y / h), 160, 255})
		}
	}
	var enc bytes.Buffer
	jpeg.Encode(&enc, img, &jpeg.Options{Quality: 85})
	body := enc.Bytes()[2:] // after SOI

	app1 := append([]byte("Exif\x00\x00"), tiff(ex)...)
	var out bytes.Buffer
	out.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	binary.Write(&out, binary.BigEndian, uint16(len(app1)+2))
	out.Write(app1)
	out.Write(body)
	return out.Bytes()
}

type entry struct {
	tag, typ uint16
	count    uint32
	data     []byte // the value; inline if 4 bytes or fewer
}

const (
	typeASCII    = 2
	typeShort    = 3
	typeLong     = 4
	typeRational = 5
)

func ascii(tag uint16, s string) entry {
	return entry{tag, typeASCII, uint32(len(s) + 1), append([]byte(s), 0)}
}

func short(tag, v uint16) entry {
	return entry{tag, typeShort, 1, binary.LittleEndian.AppendUint16(nil, v)}
}

func long(tag uint16, v uint32) entry {
	return entry{tag, typeLong, 1, binary.LittleEndian.AppendUint32(nil, v)}
}

func rationals(tag uint16, vs [3]uint32) entry {
	var b []byte
	for _, v := range vs {
		b = binary.LittleEndian.AppendUint32(b, v)
		b = binary.LittleEndian.AppendUint32(b, 1)
	}
	return entry{tag, typeRational, 3, b}
}

// tiff lays out IFD0, the EXIF IFD and the GPS IFD, little-endian.
func tiff(ex EXIF) []byte {
	var ifd0, exifIFD, gps []entry
	if ex.Make != "" {
		ifd0 = append(ifd0, ascii(0x010F, ex.Make))
	}
	if ex.Model != "" {
		ifd0 = append(ifd0, ascii(0x0110, ex.Model))
	}
	if ex.Orientation != 0 {
		ifd0 = append(ifd0, short(0x0112, ex.Orientation))
	}
	if ex.Taken != "" {
		exifIFD = append(exifIFD, ascii(0x9003, ex.Taken))
	}
	if ex.LatRef != "" {
		gps = append(gps, ascii(0x0001, ex.LatRef), rationals(0x0002, ex.Lat), ascii(0x0003, ex.LonRef), rationals(0x0004, ex.Lon))
	}
	// Offsets are from the start of the TIFF header; IFD0 starts at 8.
	size := func(es []entry) int { return 2 + 12*len(es) + 4 }
	extra := func(es []entry) int {
		n := 0
		for _, e := range es {
			if len(e.data) > 4 {
				n += len(e.data)
			}
		}
		return n
	}
	pointers := 0
	if len(exifIFD) > 0 {
		pointers++
	}
	if len(gps) > 0 {
		pointers++
	}
	ifd0Len := size(ifd0) + 12*pointers
	exifAt := 8 + ifd0Len + extra(ifd0)
	gpsAt := exifAt
	if len(exifIFD) > 0 {
		gpsAt += size(exifIFD) + extra(exifIFD)
		ifd0 = append(ifd0, long(0x8769, uint32(exifAt)))
	}
	if len(gps) > 0 {
		ifd0 = append(ifd0, long(0x8825, uint32(gpsAt)))
	}

	var b bytes.Buffer
	b.Write([]byte{'I', 'I', 42, 0})
	binary.Write(&b, binary.LittleEndian, uint32(8))
	writeIFD(&b, ifd0, 8)
	if len(exifIFD) > 0 {
		writeIFD(&b, exifIFD, exifAt)
	}
	if len(gps) > 0 {
		writeIFD(&b, gps, gpsAt)
	}
	return b.Bytes()
}

// writeIFD writes entries (sorted by tag, as TIFF requires) at offset at,
// followed by values that don't fit inline.
func writeIFD(b *bytes.Buffer, es []entry, at int) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0 && es[j].tag < es[j-1].tag; j-- {
			es[j], es[j-1] = es[j-1], es[j]
		}
	}
	binary.Write(b, binary.LittleEndian, uint16(len(es)))
	dataAt := at + 2 + 12*len(es) + 4
	var data []byte
	for _, e := range es {
		binary.Write(b, binary.LittleEndian, e.tag)
		binary.Write(b, binary.LittleEndian, e.typ)
		binary.Write(b, binary.LittleEndian, e.count)
		if len(e.data) <= 4 {
			v := make([]byte, 4)
			copy(v, e.data)
			b.Write(v)
		} else {
			binary.Write(b, binary.LittleEndian, uint32(dataAt+len(data)))
			data = append(data, e.data...)
		}
	}
	binary.Write(b, binary.LittleEndian, uint32(0)) // no next IFD
	b.Write(data)
}
