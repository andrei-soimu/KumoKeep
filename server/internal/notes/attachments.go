package notes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/andrei-soimu/KumoKeep/server/internal/apperr"
	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

// MaxAttachmentBytes caps an image added to a note.
const MaxAttachmentBytes = 25 << 20

var ErrNotAnImage = apperr.New("not_an_image", "only PNG, JPEG, GIF, WebP and AVIF images can be added to a note")

// imageExt is the extension an added image gets for its type, so its name
// always says what it is (the preview and other editors go by it).
var imageExt = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp", "image/avif": ".avif",
}

// sniffImage tells the type of an image from its first bytes; "" if it isn't
// one the preview shows.
func sniffImage(head []byte) string {
	// http.DetectContentType doesn't know AVIF: an ISO BMFF "ftyp" box with
	// an avif or avis brand.
	if len(head) >= 12 && string(head[4:8]) == "ftyp" && (string(head[8:12]) == "avif" || string(head[8:12]) == "avis") {
		return "image/avif"
	}
	t := http.DetectContentType(head)
	if imageExt[t] == "" {
		return ""
	}
	return t
}

// attachmentBase makes a file name without extension from the name the
// client gave: its extension dropped, "/", control characters and the
// characters Markdown links trip over replaced, at most 100 characters.
func attachmentBase(name string) string {
	name = strings.TrimSpace(strings.TrimSuffix(name, path.Ext(name)))
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r < 0x20 || r == 0x7f:
			return '-'
		case r == '[' || r == ']' || r == '<' || r == '>':
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	if name == "" {
		return "image"
	}
	return name
}

// Added is an image saved for a note.
type Added struct {
	Node files.Node
	// Link is the path to put in the note, relative to it and escaped for
	// Markdown: "attachments/Pasted%20image.png".
	Link string
	// Alt is the text for the image's alt, the file name without extension.
	Alt string
}

// AddAttachment saves an image in the attachments folder next to a note
// (made if needed) and returns the link to it. name is the image's file
// name as the client knows it; its extension is set from the content, and
// " 2", " 3"… are added if the name is taken.
func (s *Service) AddAttachment(ctx context.Context, userID, noteID, name string, body io.Reader) (Added, error) {
	n, _, err := s.note(ctx, userID, noteID)
	if err != nil {
		return Added{}, err
	}
	br := bufio.NewReaderSize(body, 512)
	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return Added{}, err
	}
	typ := sniffImage(head)
	if typ == "" {
		return Added{}, ErrNotAnImage
	}
	dir, err := s.attachmentsDir(ctx, userID, n)
	if err != nil {
		return Added{}, err
	}
	base, ext := attachmentBase(name), imageExt[typ]
	children, err := s.files.Children(ctx, userID, dir.ID)
	if err != nil {
		return Added{}, err
	}
	taken := make(map[string]bool, len(children))
	for _, c := range children {
		taken[strings.ToLower(c.Name)] = true
	}
	file := ""
	for i := 1; i <= 1000 && file == ""; i++ {
		f := base + ext
		if i > 1 {
			f = fmt.Sprintf("%s %d%s", base, i, ext)
		}
		if !taken[strings.ToLower(f)] {
			file = f
		}
	}
	if file == "" {
		return Added{}, files.ErrNameTaken
	}
	w, err := s.files.NewWriter(ctx, userID, dir.ID, file, 0, 0)
	if err != nil {
		return Added{}, err
	}
	if _, err := io.Copy(w, io.LimitReader(br, MaxAttachmentBytes+1)); err != nil {
		w.Abort()
		return Added{}, err
	}
	if w.Written() > MaxAttachmentBytes {
		w.Abort()
		return Added{}, files.ErrUploadTooLarge.With(map[string]any{"max_bytes": MaxAttachmentBytes})
	}
	saved, err := w.Commit()
	if err != nil {
		return Added{}, err
	}
	return Added{
		Node: *saved,
		Link: AttachmentsFolder + "/" + url.PathEscape(saved.Name),
		Alt:  strings.TrimSuffix(saved.Name, path.Ext(saved.Name)),
	}, nil
}

// attachmentsDir returns the attachments folder in a note's folder, making
// it if needed.
func (s *Service) attachmentsDir(ctx context.Context, userID string, note files.Node) (files.Node, error) {
	p := files.JoinPath(path.Dir(note.Path), AttachmentsFolder)
	dir, err := s.files.Resolve(ctx, userID, p)
	if errors.Is(err, files.ErrNotFound) {
		dir, err = s.files.Mkdir(ctx, userID, note.ParentID.String, AttachmentsFolder)
		if errors.Is(err, files.ErrNameTaken) { // made meanwhile, or a file has the name
			dir, err = s.files.Resolve(ctx, userID, p)
		}
	}
	if err != nil {
		return files.Node{}, err
	}
	if !dir.IsDir() {
		return files.Node{}, files.ErrNameTaken
	}
	return dir, nil
}
