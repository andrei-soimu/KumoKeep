package photos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "image/gif"
	_ "image/png"

	"github.com/evanoberholster/imagemeta"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// Thumbnail sizes: the longest side, in pixels. Never enlarged.
var sizes = map[string]int{
	"s": 400,  // grids
	"l": 1600, // the viewer
}

const (
	toolTimeout = 2 * time.Minute
	// maxFallbackPixels bounds what the Go fallback decodes into memory.
	maxFallbackPixels = 50_000_000
)

// errNoThumbnail means this file can't get a thumbnail here (unsupported
// type, broken file, no tool for it). Retrying won't help.
var errNoThumbnail = errors.New("no thumbnail for this file")

// Tools are the external programs used when they're installed. Without
// vipsthumbnail, JPEG, PNG, GIF, WebP and TIFF still get (JPEG) thumbnails
// from the Go fallback; without ffmpeg, videos get none.
type Tools struct {
	Vips    string // vipsthumbnail
	FFmpeg  string
	FFprobe string
}

// FindTools looks the programs up in PATH.
func FindTools() Tools {
	find := func(name string) string {
		p, _ := exec.LookPath(name)
		return p
	}
	return Tools{Vips: find("vipsthumbnail"), FFmpeg: find("ffmpeg"), FFprobe: find("ffprobe")}
}

// run runs a tool with file as /dev/fd/3: the server opened it safely, and
// no user-chosen file name reaches the tool's argument parsing.
func run(ctx context.Context, file *os.File, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "VIPS_CONCURRENCY=2", "VIPS_WARNING=0", "HOME=/nonexistent"}
	if file != nil {
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		cmd.ExtraFiles = []*os.File{file}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", filepath.Base(name), ctx.Err())
		}
		return fmt.Errorf("%s: %v: %s", filepath.Base(name), err, strings.TrimSpace(lastLine(stderr.String())))
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// makeThumbnails writes the s and l thumbnails of src into dir as
// s.<ext> and l.<ext>, and returns the format: "webp" (vips) or "jpeg".
func (t Tools) makeThumbnails(ctx context.Context, src *os.File, kind, dir string) (string, error) {
	if kind == "video" {
		if t.FFmpeg == "" {
			return "", errNoThumbnail
		}
		frame := filepath.Join(dir, "frame.jpg")
		if err := t.posterFrame(ctx, src, frame); err != nil {
			return "", err
		}
		f, err := os.Open(frame)
		if err != nil {
			return "", err
		}
		defer f.Close()
		src = f
	}
	if t.Vips != "" {
		err := t.vipsThumbnails(ctx, src, dir)
		if err == nil {
			return "webp", nil
		}
		if ctx.Err() != nil {
			return "", err
		}
		// Fall through: the Go decoder may still manage.
	}
	return "jpeg", goThumbnails(src, dir)
}

func (t Tools) vipsThumbnails(ctx context.Context, src *os.File, dir string) error {
	for name, px := range sizes {
		out := filepath.Join(dir, name+".webp") + "[Q=78,strip]"
		if err := run(ctx, src, t.Vips, "/dev/fd/3", "--size", fmt.Sprintf("%dx%d>", px, px), "-o", out); err != nil {
			return err
		}
	}
	return nil
}

// posterFrame saves a frame from a second into the video (or the first, for
// shorter ones) as a JPEG.
func (t Tools) posterFrame(ctx context.Context, src *os.File, out string) error {
	args := func(seek string) []string {
		a := []string{"-nostdin", "-v", "error", "-y"}
		if seek != "" {
			a = append(a, "-ss", seek)
		}
		return append(a, "-i", "file:/dev/fd/3", "-frames:v", "1",
			"-vf", "scale=1600:1600:force_original_aspect_ratio=decrease", "-q:v", "3", "file:"+out)
	}
	err := run(ctx, src, t.FFmpeg, args("1")...)
	if fi, statErr := os.Stat(out); err != nil || statErr != nil || fi.Size() == 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := run(ctx, src, t.FFmpeg, args("")...); err != nil {
			return fmt.Errorf("%w: %v", errNoThumbnail, err)
		}
	}
	return nil
}

// goThumbnails decodes with the standard library and writes JPEGs.
func goThumbnails(src *os.File, dir string) error {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	cfg, _, err := image.DecodeConfig(src)
	if err != nil || cfg.Width*cfg.Height > maxFallbackPixels || cfg.Width == 0 || cfg.Height == 0 {
		return errNoThumbnail
	}
	src.Seek(0, io.SeekStart)
	img, _, err := image.Decode(src)
	if err != nil {
		return errNoThumbnail
	}
	src.Seek(0, io.SeekStart)
	orientation := 1
	if ex, err := imagemeta.Decode(src); err == nil {
		orientation = int(ex.IFD0.Orientation)
	}
	img = orient(img, orientation)
	for name, px := range sizes {
		if err := writeJPEG(filepath.Join(dir, name+".jpg"), fit(img, px)); err != nil {
			return err
		}
	}
	return nil
}

// fit scales img down to fit in px×px.
func fit(img image.Image, px int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= px && h <= px {
		return img
	}
	if w >= h {
		w, h = px, max(1, h*px/w)
	} else {
		w, h = max(1, w*px/h), px
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

func writeJPEG(name string, img image.Image) error {
	f, err := os.Create(name)
	if err != nil {
		return err
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 80}); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// orient applies an EXIF orientation (1-8) so the image displays upright.
func orient(img image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := range h {
		for x := range w {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}
