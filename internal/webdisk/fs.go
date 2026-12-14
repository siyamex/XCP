package webdisk

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/net/webdav"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/files"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/userfs"
)

// Files is what Web Disk needs of the file manager's service: the same calls the panel's file manager makes,
// to the helper that runs as the account's user, so the same limits (the home folder, no symlinks) hold.
type Files interface {
	ForAccount(a *store.Account, actorID string) *files.Account
	Stat(ctx context.Context, a *files.Account, path string) (userfs.Entry, error)
	List(ctx context.Context, a *files.Account, path string) (files.Listing, error)
	Download(ctx context.Context, c auth.Client, a *files.Account, path string) (*http.Response, error)
	Upload(ctx context.Context, c auth.Client, a *files.Account, path string, overwrite bool, body io.Reader) (userfs.Entry, error)
	Op(ctx context.Context, c auth.Client, a *files.Account, op string, in map[string]any) (any, error)
}

var (
	errReadOnly = os.ErrPermission
	errIsDir    = errors.New("is a directory")
)

// dfs is a webdav.FileSystem over a folder of an account's home.
type dfs struct {
	files    Files
	acct     *files.Account
	client   auth.Client
	root     string // the folder, relative to the home; "" is the home
	readOnly bool
	maxBytes int64
}

// rel maps a WebDAV name to a path in the home. The name is cleaned as a rooted path first, so ".." cannot climb out of the root folder.
func (d *dfs) rel(name string) string {
	return strings.TrimPrefix(path.Join("/", d.root, path.Clean("/"+name)), "/")
}

// mapErr gives the errors of the file manager the shapes the WebDAV handler answers with.
func mapErr(err error) error {
	var c *apperr.Conflict
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return os.ErrNotExist
	case errors.As(err, &c) && c.Code == "exists":
		return os.ErrExist
	}
	return err
}

type info struct {
	e        userfs.Entry
	name     string
	readOnly bool
}

func (i info) Name() string { return i.name }
func (i info) Size() int64  { return i.e.Size }
func (i info) Mode() fs.FileMode {
	m := fs.FileMode(0o644)
	if i.e.Type == "dir" {
		m = fs.ModeDir | 0o755
	}
	if i.readOnly {
		m &^= 0o222
	}
	return m
}
func (i info) ModTime() time.Time { return i.e.ModTime }
func (i info) IsDir() bool        { return i.e.Type == "dir" }
func (i info) Sys() any           { return nil }

func (d *dfs) info(e userfs.Entry, name string) fs.FileInfo {
	return info{e: e, name: name, readOnly: d.readOnly}
}

func (d *dfs) stat(ctx context.Context, name string) (userfs.Entry, error) {
	e, err := d.files.Stat(ctx, d.acct, d.rel(name))
	return e, mapErr(err)
}

func (d *dfs) Stat(ctx context.Context, name string) (fs.FileInfo, error) {
	e, err := d.stat(ctx, name)
	if err != nil {
		return nil, err
	}
	if e.Type != "dir" && e.Type != "file" {
		return nil, os.ErrNotExist // a link or a device is not shown
	}
	return d.info(e, base(name)), nil
}

func base(name string) string {
	n := path.Base(path.Clean("/" + name))
	if n == "/" || n == "." {
		return "/"
	}
	return n
}

func (d *dfs) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	if d.readOnly {
		return errReadOnly
	}
	if path.Clean("/"+name) == "/" {
		return os.ErrExist
	}
	_, err := d.files.Op(ctx, d.client, d.acct, "mkdir", map[string]any{"path": d.rel(name)})
	return mapErr(err)
}

func (d *dfs) RemoveAll(ctx context.Context, name string) error {
	if d.readOnly || path.Clean("/"+name) == "/" {
		return errReadOnly // the root folder of a Web Disk is not removed
	}
	// To the trash, not for good: a mistake in a client can be undone from the file manager.
	_, err := d.files.Op(ctx, d.client, d.acct, "trash", map[string]any{"paths": []string{d.rel(name)}})
	return mapErr(err)
}

func (d *dfs) Rename(ctx context.Context, from, to string) error {
	if d.readOnly || path.Clean("/"+from) == "/" || path.Clean("/"+to) == "/" {
		return errReadOnly
	}
	_, err := d.files.Op(ctx, d.client, d.acct, "rename", map[string]any{"from": d.rel(from), "to": d.rel(to)})
	return mapErr(err)
}

func (d *dfs) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	writing := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0
	if writing && d.readOnly {
		return nil, errReadOnly
	}
	rel := d.rel(name)
	e, err := d.stat(ctx, name)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if exists && e.Type != "dir" && e.Type != "file" {
		return nil, os.ErrNotExist
	}
	if !writing {
		if !exists {
			return nil, os.ErrNotExist
		}
		return &file{d: d, ctx: ctx, rel: rel, name: base(name), entry: e}, nil
	}
	if exists && e.Type == "dir" {
		return nil, errIsDir
	}
	// The parent must be a folder that is there; a PUT does not make folders.
	if parent := path.Dir(path.Clean("/" + name)); parent != "/" {
		pe, err := d.stat(ctx, parent)
		if err != nil || pe.Type != "dir" {
			return nil, os.ErrNotExist
		}
	}
	if flag&os.O_EXCL != 0 && exists {
		return nil, os.ErrExist
	}
	tmp, err := os.CreateTemp("", "xcp-webdisk-*")
	if err != nil {
		return nil, err
	}
	_ = os.Remove(tmp.Name()) // gone when closed; nothing of a customer's file stays in a temp folder
	return &file{d: d, ctx: ctx, rel: rel, name: base(name), entry: userfs.Entry{Name: base(name), Path: rel, Type: "file", ModTime: time.Now().UTC()}, tmp: tmp}, nil
}

// file is an open file or folder. A file read is streamed from the helper; a file written is kept in a temporary
// file and stored, replacing what was there, when it is closed.
type file struct {
	d     *dfs
	ctx   context.Context
	rel   string
	name  string
	entry userfs.Entry

	body io.ReadCloser // reading
	pos  int64

	tmp     *os.File // writing
	written int64

	listed []fs.FileInfo
	didDir bool
}

func (f *file) Stat() (fs.FileInfo, error) {
	e := f.entry
	if f.tmp != nil {
		e.Size = f.written
	}
	return f.d.info(e, f.name), nil
}

func (f *file) Read(p []byte) (int, error) {
	if f.tmp != nil || f.entry.Type == "dir" {
		return 0, errors.New("not readable")
	}
	if f.body == nil {
		resp, err := f.d.files.Download(f.ctx, f.d.client, f.d.acct, f.rel) //nolint:bodyclose // kept in f.body and closed by Close or Seek
		if err != nil {
			return 0, mapErr(err)
		}
		f.body = resp.Body
		if f.pos > 0 { // the helper has no ranges: read past what a seek skipped
			if _, err := io.CopyN(io.Discard, f.body, f.pos); err != nil {
				return 0, err
			}
		}
	}
	n, err := f.body.Read(p)
	f.pos += int64(n)
	return n, err
}

func (f *file) Seek(offset int64, whence int) (int64, error) {
	if f.tmp != nil {
		return 0, errors.New("not seekable while written")
	}
	var np int64
	switch whence {
	case io.SeekStart:
		np = offset
	case io.SeekCurrent:
		np = f.pos + offset
	case io.SeekEnd:
		np = f.entry.Size + offset
	default:
		return 0, errors.New("bad whence")
	}
	if np < 0 {
		return 0, errors.New("negative position")
	}
	if np != f.pos {
		if f.body != nil {
			_ = f.body.Close()
			f.body = nil
		}
		f.pos = np
	}
	return np, nil
}

func (f *file) Write(p []byte) (int, error) {
	if f.tmp == nil {
		return 0, errReadOnly
	}
	if f.d.maxBytes > 0 && f.written+int64(len(p)) > f.d.maxBytes {
		return 0, errors.New("the file is larger than a Web Disk upload may be")
	}
	n, err := f.tmp.Write(p)
	f.written += int64(n)
	return n, err
}

func (f *file) Readdir(count int) ([]fs.FileInfo, error) {
	if f.entry.Type != "dir" {
		return nil, errors.New("not a folder")
	}
	if !f.didDir {
		l, err := f.d.files.List(f.ctx, f.d.acct, f.rel)
		if err != nil {
			return nil, mapErr(err)
		}
		for _, e := range l.Items {
			if e.Type == "dir" || e.Type == "file" { // links and devices are not shown
				f.listed = append(f.listed, f.d.info(e, e.Name))
			}
		}
		f.didDir = true
	}
	if count <= 0 {
		out := f.listed
		f.listed = nil
		return out, nil
	}
	if len(f.listed) == 0 {
		return nil, io.EOF
	}
	n := min(count, len(f.listed))
	out := f.listed[:n]
	f.listed = f.listed[n:]
	return out, nil
}

func (f *file) Close() error {
	if f.body != nil {
		_ = f.body.Close()
		f.body = nil
	}
	if f.tmp == nil {
		return nil
	}
	tmp := f.tmp
	f.tmp = nil
	defer tmp.Close()
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	_, err := f.d.files.Upload(f.ctx, f.d.client, f.d.acct, f.rel, true, tmp)
	return mapErr(err)
}
