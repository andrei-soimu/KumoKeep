// Package dav exposes a user's files over WebDAV (golang.org/x/net/webdav).
//
// Every operation goes through files.Service, never the disk directly, so
// WebDAV changes get the same name rules, quota checks and atomic writes as
// the API, and land in the change journal that sync clients follow.
//
// Semantics worth knowing:
//   - PUT replaces an existing file (WebDAV has no version check); sync
//     clients use the API, which does.
//   - DELETE moves to the trash, so a misbehaving client can't destroy data.
//   - Overwriting MOVE/COPY trash the destination first (x/net/webdav does a
//     RemoveAll before Rename).
package dav

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/net/webdav"

	"github.com/andrei-soimu/KumoKeep/server/internal/files"
)

// FS is one user's files as a webdav.FileSystem.
type FS struct {
	files *files.Service
	user  string
}

func New(svc *files.Service, userID string) *FS {
	return &FS{files: svc, user: userID}
}

var _ webdav.FileSystem = (*FS)(nil)

// osErr maps service errors to the os errors x/net/webdav turns into statuses.
func osErr(op, name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, files.ErrNotFound), errors.Is(err, files.ErrInvalidName), errors.Is(err, files.ErrNotADirectory):
		return &os.PathError{Op: op, Path: name, Err: os.ErrNotExist}
	case errors.Is(err, files.ErrNameTaken):
		return &os.PathError{Op: op, Path: name, Err: os.ErrExist}
	case errors.Is(err, files.ErrRootReadonly), errors.Is(err, files.ErrInvalidMove):
		return &os.PathError{Op: op, Path: name, Err: os.ErrPermission}
	}
	return err
}

func (fs *FS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	n, err := fs.files.Resolve(ctx, fs.user, name)
	if err != nil {
		return nil, osErr("stat", name, err)
	}
	return info{n}, nil
}

func (fs *FS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	parentPath, base := files.ParentAndName(name)
	if base == "" {
		return &os.PathError{Op: "mkdir", Path: name, Err: os.ErrExist} // the root
	}
	parent, err := fs.files.Resolve(ctx, fs.user, parentPath)
	if err != nil {
		return osErr("mkdir", name, err)
	}
	_, err = fs.files.Mkdir(ctx, fs.user, parent.ID, base)
	return osErr("mkdir", name, err)
}

// RemoveAll moves to the trash rather than deleting.
func (fs *FS) RemoveAll(ctx context.Context, name string) error {
	n, err := fs.files.Resolve(ctx, fs.user, name)
	if err != nil {
		return osErr("remove", name, err)
	}
	return osErr("remove", name, fs.files.Trash(ctx, fs.user, n.ID, 0))
}

func (fs *FS) Rename(ctx context.Context, oldName, newName string) error {
	n, err := fs.files.Resolve(ctx, fs.user, oldName)
	if err != nil {
		return osErr("rename", oldName, err)
	}
	parentPath, base := files.ParentAndName(newName)
	if base == "" {
		return &os.PathError{Op: "rename", Path: newName, Err: os.ErrPermission}
	}
	parent, err := fs.files.Resolve(ctx, fs.user, parentPath)
	if err != nil {
		return osErr("rename", newName, err)
	}
	_, err = fs.files.Move(ctx, fs.user, n.ID, parent.ID, base, 0)
	return osErr("rename", newName, err)
}

func (fs *FS) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	existing, err := fs.files.Resolve(ctx, fs.user, name)
	exists := err == nil
	if err != nil && !errors.Is(err, files.ErrNotFound) {
		return nil, osErr("open", name, err)
	}

	writing := flag&(os.O_WRONLY|os.O_RDWR) != 0 && (flag&os.O_TRUNC != 0 || !exists)
	if writing {
		if exists && existing.IsDir() {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EISDIR}
		}
		if !exists && flag&os.O_CREATE == 0 {
			return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
		}
		parentPath, base := files.ParentAndName(name)
		if base == "" {
			return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
		}
		parent, err := fs.files.Resolve(ctx, fs.user, parentPath)
		if err != nil {
			return nil, osErr("open", name, err)
		}
		w, err := fs.files.NewWriter(ctx, fs.user, parent.ID, base, files.AnyVersion, 0)
		if err != nil {
			return nil, osErr("open", name, err)
		}
		return &writeFile{w: w, body: bodyFrom(ctx)}, nil
	}

	if !exists {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	if existing.IsDir() {
		return &dirFile{fs: fs, ctx: ctx, node: existing}, nil
	}
	f, n, err := fs.files.Open(ctx, fs.user, existing.ID)
	if err != nil {
		return nil, osErr("open", name, err)
	}
	return &readFile{File: f, node: n}, nil
}

// info is a node as an os.FileInfo, with the optional webdav interfaces for
// real content types and content-hash ETags.
type info struct{ n files.Node }

func (i info) Name() string       { return i.n.Name }
func (i info) Size() int64        { return i.n.Size }
func (i info) ModTime() time.Time { return time.UnixMilli(i.n.MtimeMs) }
func (i info) IsDir() bool        { return i.n.IsDir() }
func (i info) Sys() any           { return nil }
func (i info) Mode() os.FileMode {
	if i.n.IsDir() {
		return os.ModeDir | 0o700
	}
	return 0o600
}

func (i info) ContentType(context.Context) (string, error) {
	if i.n.IsDir() || i.n.Mime == "" {
		return "", webdav.ErrNotImplemented
	}
	return i.n.Mime, nil
}

func (i info) ETag(context.Context) (string, error) {
	if i.n.IsDir() || i.n.Sha256 == nil {
		return "", webdav.ErrNotImplemented
	}
	return `"` + hex.EncodeToString(i.n.Sha256) + `"`, nil
}

var errIsDir = errors.New("is a directory")
var errReadOnly = errors.New("file not opened for writing")
var errWriteOnly = errors.New("file opened for writing")

// readFile serves a file's content.
type readFile struct {
	*os.File
	node files.Node
}

func (f *readFile) Stat() (os.FileInfo, error)         { return info{f.node}, nil }
func (f *readFile) Readdir(int) ([]os.FileInfo, error) { return nil, errReadOnly }
func (f *readFile) Write([]byte) (int, error)          { return 0, errReadOnly }

// dirFile lists a folder.
type dirFile struct {
	fs       *FS
	ctx      context.Context
	node     files.Node
	children []os.FileInfo
	loaded   bool
	pos      int
}

func (d *dirFile) Close() error                   { return nil }
func (d *dirFile) Read([]byte) (int, error)       { return 0, errIsDir }
func (d *dirFile) Write([]byte) (int, error)      { return 0, errIsDir }
func (d *dirFile) Seek(int64, int) (int64, error) { return 0, nil }
func (d *dirFile) Stat() (os.FileInfo, error)     { return info{d.node}, nil }

func (d *dirFile) Readdir(count int) ([]os.FileInfo, error) {
	if !d.loaded {
		kids, err := d.fs.files.Children(d.ctx, d.fs.user, d.node.ID)
		if err != nil {
			return nil, osErr("readdir", d.node.Path, err)
		}
		for _, k := range kids {
			d.children = append(d.children, info{k})
		}
		d.loaded = true
	}
	rest := d.children[d.pos:]
	if count <= 0 {
		d.pos = len(d.children)
		return rest, nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	n := min(count, len(rest))
	d.pos += n
	return rest[:n], nil
}

// writeFile receives a PUT body and publishes it on Close.
type writeFile struct {
	w    *files.FileWriter
	body *Body
	err  error
}

func (f *writeFile) Write(p []byte) (int, error) { return f.w.Write(p) }
func (f *writeFile) Read([]byte) (int, error)    { return 0, errWriteOnly }
func (f *writeFile) Seek(int64, int) (int64, error) {
	return 0, errWriteOnly
}
func (f *writeFile) Readdir(int) ([]os.FileInfo, error) { return nil, errWriteOnly }

// Close publishes the file, unless the request body broke off: x/net/webdav
// calls Close even when copying the body failed, and a dropped connection
// must not replace a file with a truncated copy.
func (f *writeFile) Close() error {
	if err := f.body.incomplete(f.w.Written()); err != nil {
		f.w.Abort()
		f.err = err
		return err
	}
	_, f.err = f.w.Commit()
	return f.err
}

// Stat is called before Close; its ETag is read after, from the committed node.
func (f *writeFile) Stat() (os.FileInfo, error) { return writeInfo{f}, nil }

type writeInfo struct{ f *writeFile }

func (i writeInfo) Name() string       { return i.f.w.Name() }
func (i writeInfo) Size() int64        { return i.f.w.Written() }
func (i writeInfo) Mode() os.FileMode  { return 0o600 }
func (i writeInfo) ModTime() time.Time { return time.Now() }
func (i writeInfo) IsDir() bool        { return false }
func (i writeInfo) Sys() any           { return nil }
func (i writeInfo) ETag(ctx context.Context) (string, error) {
	if n := i.f.w.Node(); n != nil {
		return info{*n}.ETag(ctx)
	}
	return "", webdav.ErrNotImplemented
}

// Body wraps a PUT request body to tell the filesystem whether it arrived
// complete. The HTTP handler installs it with WithBody.
type Body struct {
	io.ReadCloser
	Expected int64 // Content-Length, or -1 if unknown (chunked)
	read     int64
	err      error
}

func (b *Body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	if err != nil && err != io.EOF && b.err == nil {
		b.err = err
	}
	return n, err
}

var errIncomplete = errors.New("request body incomplete")

func (b *Body) incomplete(written int64) error {
	if b == nil {
		return nil
	}
	if b.err != nil {
		return b.err
	}
	if b.Expected >= 0 && written != b.Expected {
		return errIncomplete
	}
	return nil
}

type bodyKey struct{}

// WithBody makes the request body's completeness visible to OpenFile.
func WithBody(ctx context.Context, b *Body) context.Context {
	return context.WithValue(ctx, bodyKey{}, b)
}

func bodyFrom(ctx context.Context) *Body {
	b, _ := ctx.Value(bodyKey{}).(*Body)
	return b
}
