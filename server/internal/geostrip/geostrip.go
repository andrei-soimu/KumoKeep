// Package geostrip hides where a photo or video was taken, for files served
// through public share links.
//
// It finds the location in a file's metadata and returns patches that
// overwrite it in place: the file keeps its size and everything else (date
// taken, orientation, camera), so range requests and seeking in videos keep
// working and nothing is re-encoded. Covered:
//
//   - EXIF GPS (the GPS IFD is emptied) in JPEG, PNG (eXIf), WebP, TIFF and
//     raw formats built on TIFF (DNG and most others), and HEIC/HEIF/AVIF.
//   - PNG text chunks holding location (ImageMagick writes exif:GPSLatitude,
//     photoshop:City…, and XMP as a compressed "Raw profile type xmp"):
//     compressed ones can't be edited in place, so they become empty
//     private chunks that decoders skip.
//   - XMP location properties (exif:GPS…, photoshop:City/State/Country,
//     Iptc4xmpCore:Location, Iptc4xmpExt:LocationShown/Created…) in the same
//     formats, blanked with spaces.
//   - MP4/MOV location: the ©xyz and loci boxes and the values of
//     QuickTime's com.apple.quicktime.location.* keys become zeroed "free"
//     boxes, which players skip.
//
// Anything it can't parse is served unchanged; Patches never fails a
// download.
package geostrip

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Patch replaces len(Data) bytes at Off.
type Patch struct {
	Off  int64
	Data []byte
}

// maxRead caps how much of a file is read to find metadata: a JPEG's or
// WebP's metadata segments, a PNG chunk, an HEIC item or an MP4 moov box.
const maxRead = 32 << 20

// Patches returns the patches that remove location metadata from the file;
// none if it has none or isn't a format this package knows.
func Patches(r io.ReaderAt, size int64) []Patch {
	head := make([]byte, 16)
	n, _ := r.ReadAt(head, 0)
	head = head[:n]
	f := &file{r: r, size: size}
	switch {
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		f.jpeg()
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		f.png()
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		f.webp()
	case bytes.HasPrefix(head, []byte("II*\x00")) || bytes.HasPrefix(head, []byte("MM\x00*")):
		f.tiff(0, size)
	case len(head) >= 8 && isBoxType(head[4:8]):
		f.boxes(0, size, 0)
	}
	slices.SortFunc(f.patches, func(a, b Patch) int { return int(a.Off - b.Off) })
	return f.patches
}

type file struct {
	r       io.ReaderAt
	size    int64
	patches []Patch
}

func (f *file) read(off, n int64) ([]byte, bool) {
	if off < 0 || n < 0 || n > maxRead || off+n > f.size {
		return nil, false
	}
	b := make([]byte, n)
	if _, err := f.r.ReadAt(b, off); err != nil && !(errors.Is(err, io.EOF) && off+n == f.size) {
		return nil, false
	}
	return b, true
}

func (f *file) add(off int64, data []byte) {
	if len(data) > 0 {
		f.patches = append(f.patches, Patch{Off: off, Data: data})
	}
}

// ---- JPEG

func (f *file) jpeg() {
	off := int64(2)
	for off+4 <= f.size {
		h, ok := f.read(off, 4)
		if !ok || h[0] != 0xFF {
			return
		}
		marker := h[1]
		switch {
		case marker == 0xFF: // fill byte
			off++
			continue
		case marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			off += 2
			continue
		case marker == 0xDA || marker == 0xD9: // image data: no metadata after
			return
		}
		n := int64(binary.BigEndian.Uint16(h[2:]))
		if n < 2 {
			return
		}
		if marker == 0xE1 {
			f.jpegApp1(off+4, n-2)
		}
		off += 2 + n
	}
}

var (
	exifID   = []byte("Exif\x00\x00")
	xmpID    = []byte("http://ns.adobe.com/xap/1.0/\x00")
	xmpExtID = []byte("http://ns.adobe.com/xmp/extension/\x00")
)

func (f *file) jpegApp1(off, n int64) {
	b, ok := f.read(off, n)
	if !ok {
		return
	}
	switch {
	case bytes.HasPrefix(b, exifID):
		f.tiff(off+6, n-6)
	case bytes.HasPrefix(b, xmpID):
		f.xmp(off+int64(len(xmpID)), b[len(xmpID):])
	case bytes.HasPrefix(b, xmpExtID) && len(b) >= len(xmpExtID)+40: // GUID, length, offset
		start := len(xmpExtID) + 40
		f.xmp(off+int64(start), b[start:])
	}
}

// ---- PNG: chunks carry a CRC, so changed chunks get a new one.

func (f *file) png() {
	off := int64(8)
	for off+12 <= f.size {
		h, ok := f.read(off, 8)
		if !ok {
			return
		}
		n := int64(binary.BigEndian.Uint32(h))
		typ := string(h[4:8])
		if typ == "IEND" || off+12+n > f.size {
			return
		}
		switch typ {
		case "eXIf", "iTXt", "tEXt", "zTXt":
			f.pngChunk(off, typ, n)
		}
		off += 12 + n
	}
}

func (f *file) pngChunk(off int64, typ string, n int64) {
	data, ok := f.read(off+8, n)
	if !ok {
		return
	}
	sub := &file{r: bytes.NewReader(data), size: n}
	if typ == "eXIf" {
		sub.tiff(0, n)
	} else {
		// Text: keyword\0, then for zTXt a compression method, for iTXt a
		// compression flag and method, language\0 and translated keyword\0.
		kw, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			return
		}
		compressed := typ == "zTXt"
		if typ == "iTXt" {
			if len(rest) < 2 {
				return
			}
			compressed, rest = rest[0] == 1, rest[2:]
			for range 2 {
				_, after, ok := bytes.Cut(rest, []byte{0})
				if !ok {
					return
				}
				rest = after
			}
		} else if compressed {
			rest = rest[min(1, len(rest)):]
		}
		switch {
		case locationKey.Match(kw):
			// ImageMagick copies EXIF and XMP values into text chunks
			// named after them: exif:GPSLatitude, photoshop:City.
			f.nullChunk(off, n)
			return
		case compressed:
			// Compressed metadata can't be edited in place: dropped if
			// it says where.
			if text, ok := inflate(rest); ok && hasLocation(string(kw), text) {
				f.nullChunk(off, n)
			}
			return
		case string(kw) == "XML:com.adobe.xmp":
			sub.xmp(int64(len(data)-len(rest)), rest)
		}
	}
	if len(sub.patches) == 0 {
		return
	}
	for _, p := range sub.patches {
		copy(data[p.Off:], p.Data)
	}
	f.add(off+8, data)
	f.add(off+8+n, pngCRC(typ, data))
}

// nullChunk turns a PNG chunk into a zeroed private ancillary chunk
// ("nuLl"), which decoders skip.
func (f *file) nullChunk(off, n int64) {
	f.add(off+4, []byte("nuLl"))
	f.add(off+8, make([]byte, n))
	f.add(off+8+n, pngCRC("nuLl", make([]byte, n)))
}

func pngCRC(typ string, data []byte) []byte {
	crc := crc32.NewIEEE()
	crc.Write([]byte(typ))
	crc.Write(data)
	return binary.BigEndian.AppendUint32(nil, crc.Sum32())
}

// locationKey matches text chunk keywords for location values.
var locationKey = regexp.MustCompile(`^(?:[\w.-]*:)?(?:` + locationNames + `)$`)

func inflate(b []byte) ([]byte, bool) {
	zr, err := zlib.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	out, err := io.ReadAll(io.LimitReader(zr, maxRead))
	return out, err == nil
}

// hasLocation tells whether compressed PNG text holds location: XMP (as is,
// or ImageMagick's hex "Raw profile type xmp") or EXIF ("Raw profile type
// exif"/"APP1").
func hasLocation(keyword string, text []byte) bool {
	if raw, ok := strings.CutPrefix(keyword, "Raw profile type "); ok {
		// "\n<name>\n   <length>\n<hex, in lines>"
		lines := bytes.SplitN(bytes.TrimLeft(text, "\n"), []byte("\n"), 3)
		if len(lines) < 3 {
			return false
		}
		b, err := hex.DecodeString(string(bytes.Join(bytes.Fields(lines[2]), nil)))
		if err != nil {
			return false
		}
		switch raw {
		case "xmp":
			text = b
		case "exif", "APP1":
			b = bytes.TrimPrefix(b, exifID)
			sub := &file{r: bytes.NewReader(b), size: int64(len(b))}
			sub.tiff(0, sub.size)
			return len(sub.patches) > 0
		default:
			return false
		}
	}
	sub := &file{r: bytes.NewReader(text), size: int64(len(text))}
	sub.xmp(0, text)
	return len(sub.patches) > 0
}

// ---- WebP

func (f *file) webp() {
	off := int64(12)
	for off+8 <= f.size {
		h, ok := f.read(off, 8)
		if !ok {
			return
		}
		n := int64(binary.LittleEndian.Uint32(h[4:]))
		switch string(h[:4]) {
		case "EXIF":
			if b, ok := f.read(off+8, min(n, 6)); ok && bytes.Equal(b, exifID) {
				f.tiff(off+14, n-6)
			} else {
				f.tiff(off+8, n)
			}
		case "XMP ":
			if b, ok := f.read(off+8, n); ok {
				f.xmp(off+8, b)
			}
		}
		off += 8 + n + n%2
	}
}

// ---- TIFF (EXIF)

const (
	tagGPSInfo = 0x8825
	tagXMP     = 0x02BC
)

// typeSize is the size of one value of each TIFF field type.
var typeSize = map[uint16]int64{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 6: 1, 7: 1, 8: 2, 9: 4, 10: 8, 11: 4, 12: 8, 13: 4, 16: 8, 17: 8, 18: 8}

// tiff empties the GPS IFD of the TIFF structure at base (n bytes long;
// offsets inside it are relative to base) and blanks location in its XMP.
func (f *file) tiff(base, n int64) {
	n = min(n, f.size-base) // a container may claim more than there is
	h, ok := f.read(base, 8)
	if !ok {
		return
	}
	var bo binary.ByteOrder
	switch string(h[:4]) {
	case "II*\x00":
		bo = binary.LittleEndian
	case "MM\x00*":
		bo = binary.BigEndian
	default:
		return
	}
	ifd := int64(bo.Uint32(h[4:]))
	entries, ok := f.ifdEntries(base, n, ifd, bo)
	if !ok {
		return
	}
	for _, e := range entries {
		switch e.tag {
		case tagGPSInfo:
			if e.typ == 4 || e.typ == 13 {
				f.emptyIFD(base, n, int64(bo.Uint32(e.value)), bo)
			}
		case tagXMP:
			if off, size, outside := e.data(bo); outside && off+size <= n {
				if b, ok := f.read(base+off, size); ok {
					f.xmp(base+off, b)
				}
			}
		}
	}
}

type ifdEntry struct {
	tag, typ uint16
	count    uint32
	value    []byte // the 4 value/offset bytes
	at       int64  // offset of the entry, relative to the TIFF start
}

// data is where an entry's values are, relative to the TIFF start, when they
// don't fit in the entry itself.
func (e ifdEntry) data(bo binary.ByteOrder) (off, size int64, outside bool) {
	size = typeSize[e.typ] * int64(e.count)
	if size <= 4 {
		return e.at + 8, size, false
	}
	return int64(bo.Uint32(e.value)), size, true
}

func (f *file) ifdEntries(base, n, ifd int64, bo binary.ByteOrder) ([]ifdEntry, bool) {
	if ifd < 8 || ifd+2 > n {
		return nil, false
	}
	c, ok := f.read(base+ifd, 2)
	if !ok {
		return nil, false
	}
	count := int64(bo.Uint16(c))
	if ifd+2+12*count > n {
		return nil, false
	}
	b, ok := f.read(base+ifd+2, 12*count)
	if !ok {
		return nil, false
	}
	entries := make([]ifdEntry, count)
	for i := range entries {
		e := b[12*i:]
		entries[i] = ifdEntry{tag: bo.Uint16(e), typ: bo.Uint16(e[2:]), count: bo.Uint32(e[4:]), value: e[8:12], at: ifd + 2 + 12*int64(i)}
	}
	return entries, true
}

// emptyIFD zeroes an IFD and the values it points to: an IFD with no
// entries and no next IFD, which readers take as "no GPS".
func (f *file) emptyIFD(base, n, ifd int64, bo binary.ByteOrder) {
	entries, ok := f.ifdEntries(base, n, ifd, bo)
	if !ok {
		return
	}
	for _, e := range entries {
		if off, size, outside := e.data(bo); outside && off >= 8 && off+size <= n {
			f.add(base+off, make([]byte, size))
		}
	}
	size := 2 + 12*int64(len(entries)) + 4
	if ifd+size > n {
		size = n - ifd
	}
	f.add(base+ifd, make([]byte, size))
}

// ---- XMP

// locationNames are the XMP properties (local names, any namespace) that
// say where a photo was taken.
const locationNames = `GPS[A-Za-z0-9]*|City|State|Country|CountryCode|CountryName|Location|Sublocation|ProvinceState|LocationCreated|LocationShown|WorldRegion`

var (
	// exif:GPSLatitude="41,53.4N" as an attribute.
	xmpAttr = regexp.MustCompile(`[A-Za-z_][\w.-]*:(?:` + locationNames + `)\s*=\s*(?:"[^"]*"|'[^']*')`)
	// <photoshop:City>Rome</photoshop:City> and structures: the opening tag.
	xmpElem = regexp.MustCompile(`<([A-Za-z_][\w.-]*:(?:` + locationNames + `))[\s/>]`)
)

// xmp blanks location properties in an XMP packet at off with spaces: the
// XML stays valid and the same length.
func (f *file) xmp(off int64, b []byte) {
	for _, m := range xmpAttr.FindAllIndex(b, -1) {
		f.add(off+int64(m[0]), bytes.Repeat([]byte(" "), m[1]-m[0]))
	}
	for _, m := range xmpElem.FindAllSubmatchIndex(b, -1) {
		start, name := m[0], b[m[2]:m[3]]
		tagEnd := bytes.IndexByte(b[start:], '>')
		if tagEnd < 0 {
			continue
		}
		end := start + tagEnd + 1
		if b[end-2] != '/' { // not <x:City/>: up to its closing tag
			c := bytes.Index(b[end:], append(append([]byte("</"), name...), '>'))
			if c < 0 {
				continue
			}
			end += c + len(name) + 3
		}
		f.add(off+int64(start), bytes.Repeat([]byte(" "), end-start))
	}
}

// ---- ISO base media (HEIC/HEIF/AVIF, MP4, MOV)

func isBoxType(t []byte) bool {
	switch string(t) {
	case "ftyp", "moov", "mdat", "free", "skip", "wide", "meta", "pnot":
		return true
	}
	return false
}

type box struct {
	typ        string
	off, start int64 // the box, and its content after the header
	end        int64
}

// children lists the boxes between off and end.
func (f *file) children(off, end int64) []box {
	var out []box
	for off+8 <= end {
		h, ok := f.read(off, 8)
		if !ok {
			break
		}
		size, hdr := int64(binary.BigEndian.Uint32(h)), int64(8)
		switch size {
		case 0:
			size = end - off
		case 1:
			l, ok := f.read(off+8, 8)
			if !ok {
				return out
			}
			size, hdr = int64(binary.BigEndian.Uint64(l)), 16
		}
		if size < hdr || off+size > end {
			break
		}
		out = append(out, box{typ: string(h[4:8]), off: off, start: off + hdr, end: off + size})
		off += size
	}
	return out
}

// freeBox turns a box into a zeroed "free" box, which readers skip.
func (f *file) freeBox(b box) {
	f.add(b.off+4, []byte("free"))
	if b.end-b.start <= maxRead {
		f.add(b.start, make([]byte, b.end-b.start))
	}
}

func (f *file) boxes(off, end int64, depth int) {
	if depth > 8 {
		return
	}
	for _, b := range f.children(off, end) {
		switch b.typ {
		case "moov", "trak", "udta":
			f.boxes(b.start, b.end, depth+1)
		case "meta":
			f.meta(b)
		case "\xa9xyz", "loci":
			f.freeBox(b)
		}
	}
}

// meta is a full box in ISO files (version and flags, zero, first) but not
// in QuickTime's moov/meta, which starts with a box (a non-zero size).
func (f *file) meta(b box) {
	start := b.start
	if h, ok := f.read(start, 4); ok && binary.BigEndian.Uint32(h) == 0 {
		start += 4
	}
	kids := f.children(start, b.end)
	var iinf, iloc, keys, ilst *box
	for i := range kids {
		switch kids[i].typ {
		case "iinf":
			iinf = &kids[i]
		case "iloc":
			iloc = &kids[i]
		case "keys":
			keys = &kids[i]
		case "ilst":
			ilst = &kids[i]
		}
	}
	if iinf != nil && iloc != nil {
		f.items(*iinf, *iloc)
	}
	if keys != nil && ilst != nil {
		f.quickTimeKeys(*keys, *ilst)
	}
}

// items finds the Exif and XMP items of an HEIF file and cleans them.
func (f *file) items(iinf, iloc box) {
	info, ok := f.read(iinf.start, iinf.end-iinf.start)
	if !ok || len(info) < 6 {
		return
	}
	hdr := 6
	if info[0] != 0 { // version 1+: 32-bit count
		hdr = 8
	}
	if len(info) < hdr {
		return
	}
	kinds := map[uint32]string{} // item id → "exif" or "xmp"
	sub := &file{r: bytes.NewReader(info), size: int64(len(info))}
	for _, e := range sub.children(int64(hdr), int64(len(info))) {
		if e.typ != "infe" {
			continue
		}
		b := info[e.start:e.end]
		if len(b) < 4 || b[0] < 2 {
			continue
		}
		var id uint32
		var rest []byte
		if b[0] == 2 {
			if len(b) < 12 {
				continue
			}
			id, rest = uint32(binary.BigEndian.Uint16(b[4:])), b[8:]
		} else {
			if len(b) < 14 {
				continue
			}
			id, rest = binary.BigEndian.Uint32(b[4:]), b[10:]
		}
		switch string(rest[:4]) {
		case "Exif":
			kinds[id] = "exif"
		case "mime":
			_, after, _ := bytes.Cut(rest[4:], []byte{0}) // item name
			ct, _, _ := bytes.Cut(after, []byte{0})
			if string(ct) == "application/rdf+xml" {
				kinds[id] = "xmp"
			}
		}
	}
	if len(kinds) == 0 {
		return
	}
	for id, ext := range f.locations(iloc) {
		switch kinds[id] {
		case "exif":
			// A 4-byte offset to the TIFF header, then the EXIF.
			if h, ok := f.read(ext[0], 4); ok {
				skip := 4 + int64(binary.BigEndian.Uint32(h))
				if skip < ext[1] {
					f.tiff(ext[0]+skip, ext[1]-skip)
				}
			}
		case "xmp":
			if b, ok := f.read(ext[0], ext[1]); ok {
				f.xmp(ext[0], b)
			}
		}
	}
}

// locations reads an iloc box: item id → [offset, length] in the file, for
// items stored in the file in one extent.
func (f *file) locations(iloc box) map[uint32][2]int64 {
	b, ok := f.read(iloc.start, iloc.end-iloc.start)
	if !ok || len(b) < 8 {
		return nil
	}
	version := b[0]
	offSize, lenSize := int(b[4]>>4), int(b[4]&15)
	baseSize, idxSize := int(b[5]>>4), int(b[5]&15)
	if version == 0 {
		idxSize = 0
	}
	p := 6
	num := func(n int) (int64, bool) {
		if p+n > len(b) {
			return 0, false
		}
		var v int64
		for _, c := range b[p : p+n] {
			v = v<<8 | int64(c)
		}
		p += n
		return v, true
	}
	idSize := 2
	if version == 2 {
		idSize = 4
	}
	count, ok := num(idSize)
	if !ok {
		return nil
	}
	out := map[uint32][2]int64{}
	for range count {
		id, ok := num(idSize)
		if !ok {
			return out
		}
		method := int64(0)
		if version >= 1 {
			if method, ok = num(2); !ok {
				return out
			}
			method &= 15
		}
		if _, ok = num(2); !ok { // data reference index
			return out
		}
		baseOff, ok1 := num(baseSize)
		extents, ok2 := num(2)
		if !ok1 || !ok2 {
			return out
		}
		var first [2]int64
		for i := range extents {
			if _, ok = num(idxSize); !ok {
				return out
			}
			o, ok1 := num(offSize)
			l, ok2 := num(lenSize)
			if !ok1 || !ok2 {
				return out
			}
			if i == 0 {
				first = [2]int64{baseOff + o, l}
			}
		}
		if method == 0 && extents == 1 && first[1] > 0 {
			out[uint32(id)] = first
		}
	}
	return out
}

// quickTimeKeys turns the ilst entries for location keys into free boxes.
func (f *file) quickTimeKeys(keys, ilst box) {
	b, ok := f.read(keys.start, keys.end-keys.start)
	if !ok || len(b) < 8 {
		return
	}
	count := binary.BigEndian.Uint32(b[4:])
	loc := map[uint32]bool{}
	p := 8
	for i := uint32(1); i <= count && p+8 <= len(b); i++ {
		size := int(binary.BigEndian.Uint32(b[p:]))
		if size < 8 || p+size > len(b) {
			return
		}
		key := string(b[p+8 : p+size])
		if bytes.HasPrefix([]byte(key), []byte("com.apple.quicktime.location.")) {
			loc[i] = true
		}
		p += size
	}
	if len(loc) == 0 {
		return
	}
	for _, e := range f.children(ilst.start, ilst.end) {
		if idx := binary.BigEndian.Uint32([]byte(e.typ)); loc[idx] {
			f.freeBox(e)
		}
	}
}

// ---- Serving

// Reader serves a file with patches applied. It reads through to rs and
// overlays the patched bytes.
type Reader struct {
	rs      io.ReadSeeker
	patches []Patch
	pos     int64
}

func NewReader(rs io.ReadSeeker, patches []Patch) *Reader {
	return &Reader{rs: rs, patches: patches}
}

func (r *Reader) Read(p []byte) (int, error) {
	n, err := r.rs.Read(p)
	for _, pt := range r.patches {
		lo, hi := max(pt.Off, r.pos), min(pt.Off+int64(len(pt.Data)), r.pos+int64(n))
		if lo < hi {
			copy(p[lo-r.pos:hi-r.pos], pt.Data[lo-pt.Off:hi-pt.Off])
		}
	}
	r.pos += int64(n)
	return n, err
}

func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	pos, err := r.rs.Seek(offset, whence)
	if err == nil {
		r.pos = pos
	}
	return pos, err
}
