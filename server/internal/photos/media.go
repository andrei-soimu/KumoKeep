package photos

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/evanoberholster/imagemeta"
	"github.com/evanoberholster/imagemeta/meta"
)

// media types by extension; the system's MIME database varies too much.
var mediaTypes = map[string]struct{ kind, mime string }{
	".jpg": {"image", "image/jpeg"}, ".jpeg": {"image", "image/jpeg"}, ".png": {"image", "image/png"},
	".gif": {"image", "image/gif"}, ".webp": {"image", "image/webp"}, ".heic": {"image", "image/heic"},
	".heif": {"image", "image/heif"}, ".avif": {"image", "image/avif"}, ".tif": {"image", "image/tiff"},
	".tiff": {"image", "image/tiff"},
	".mp4":  {"video", "video/mp4"}, ".m4v": {"video", "video/mp4"}, ".mov": {"video", "video/quicktime"},
	".webm": {"video", "video/webm"}, ".mkv": {"video", "video/x-matroska"}, ".3gp": {"video", "video/3gpp"},
	".avi": {"video", "video/x-msvideo"},
}

// mediaOf says whether a file name is a photo or video, and its type.
func mediaOf(name string) (kind, mime string, ok bool) {
	t, ok := mediaTypes[strings.ToLower(path.Ext(name))]
	return t.kind, t.mime, ok
}

// browserImage reports whether browsers show this image type themselves,
// so the original can stand in for a thumbnail that couldn't be made.
func browserImage(mime string) bool {
	switch mime {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/avif":
		return true
	}
	return false
}

// metadata is what the index keeps about a photo or video.
type metadata struct {
	Taken      time.Time // zero if unknown
	TakenLocal bool      // Taken is a wall-clock time (EXIF), zone unknown, stored as UTC
	Width      int
	Height     int
	DurationMs int64
	Camera     string
	Lat, Lon   *float64
	Sideways   bool // EXIF orientation turns the stored image 90°
}

// imageMeta reads EXIF. It never fails: missing or broken metadata just
// leaves fields empty.
func imageMeta(f io.ReadSeeker) metadata {
	var m metadata
	ex, err := imagemeta.Decode(f)
	if err != nil {
		return m
	}
	if d := ex.SelectedDate(); !d.IsZero() && d.Year() > 1900 {
		// EXIF times are the camera's local time: keep the wall clock.
		m.Taken = time.Date(d.Year(), d.Month(), d.Day(), d.Hour(), d.Minute(), d.Second(), 0, time.UTC)
		m.TakenLocal = true
	}
	w, h := int(ex.IFD0.ImageWidth), int(ex.IFD0.ImageHeight)
	if ex.ExifIFD.PixelXDimension > 0 && ex.ExifIFD.PixelYDimension > 0 {
		w, h = int(ex.ExifIFD.PixelXDimension), int(ex.ExifIFD.PixelYDimension)
	}
	m.Sideways = rotated(ex.IFD0.Orientation)
	if m.Sideways {
		w, h = h, w
	}
	m.Width, m.Height = w, h
	m.Camera = camera(ex.CameraMake(), ex.IFD0.Model)
	if lat, lon := ex.GPS.Latitude(), ex.GPS.Longitude(); (lat != 0 || lon != 0) && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 {
		m.Lat, m.Lon = &lat, &lon
	}
	return m
}

// rotated reports whether an EXIF orientation turns the image sideways.
func rotated(o meta.Orientation) bool {
	return o >= 5 && o <= 8
}

// maxCameraRunes caps the camera name kept from EXIF.
const maxCameraRunes = 100

// camera joins make and model without repeating the make ("Apple iPhone
// 15", "Canon EOS R6", not "Canon Canon EOS R6"). EXIF strings can hold
// anything, so control characters and invalid UTF-8 are dropped and the
// result is capped.
func camera(make, model string) string {
	make, model = cleanEXIF(make), cleanEXIF(model)
	var s string
	switch {
	case make == "" || strings.HasPrefix(strings.ToLower(model), strings.ToLower(make)):
		s = model
	case model == "":
		s = make
	default:
		s = make + " " + model
	}
	if r := []rune(s); len(r) > maxCameraRunes {
		s = strings.TrimSpace(string(r[:maxCameraRunes]))
	}
	return s
}

func cleanEXIF(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.TrimSpace(s)
}

// videoMeta asks ffprobe for a video's size, length and creation time.
func videoMeta(ctx context.Context, ffprobe string, file *os.File) metadata {
	var m metadata
	if ffprobe == "" {
		return m
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return m
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-print_format", "json",
		"-show_entries", "format=duration:format_tags=creation_time:stream=codec_type,width,height:stream_side_data=rotation:stream_tags=rotate",
		"file:/dev/fd/3")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.ExtraFiles = []*os.File{file}
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return m
	}
	var probe struct {
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			CodecType string            `json:"codec_type"`
			Width     int               `json:"width"`
			Height    int               `json:"height"`
			Tags      map[string]string `json:"tags"`
			SideData  []struct {
				Rotation float64 `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
	}
	if json.Unmarshal(out.Bytes(), &probe) != nil {
		return m
	}
	if d, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && d > 0 {
		m.DurationMs = int64(d * 1000)
	}
	if t, err := time.Parse(time.RFC3339Nano, probe.Format.Tags["creation_time"]); err == nil && t.Year() > 1970 {
		// Videos store UTC; there's no local time to keep.
		m.Taken = t.UTC()
	}
	for _, s := range probe.Streams {
		if s.CodecType != "video" || s.Width == 0 {
			continue
		}
		m.Width, m.Height = s.Width, s.Height
		rot := 0.0
		if len(s.SideData) > 0 {
			rot = s.SideData[0].Rotation
		} else if r, err := strconv.ParseFloat(s.Tags["rotate"], 64); err == nil {
			rot = r
		}
		if int(rot)%180 != 0 {
			m.Width, m.Height = m.Height, m.Width
		}
		break
	}
	return m
}
