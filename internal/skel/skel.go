// Package skel reads and writes the skeleton of new accounts' home folders
// (ADM-ACC-15): folders and regular files that every new account of an
// owner starts with. The panel checks an upload once and keeps it as a
// canonical tar.gz; the agent unpacks that into a new home while root still
// owns it.
package skel

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"
)

// Limits of a skeleton. The packed form travels in one agent call.
const (
	MaxUpload  = 3 << 20  // the archive as uploaded
	MaxPacked  = 4 << 20  // the canonical tar.gz
	MaxBytes   = 20 << 20 // unpacked
	MaxEntries = 500
	MaxDepth   = 12
)

// ErrInvalid is a skeleton that cannot be used; the message says why.
var ErrInvalid = errors.New("invalid skeleton")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// reserved are top-level names the panel manages itself.
var reserved = map[string]bool{"tmp": true, ".xcp": true}

// Entry is one folder or file of a skeleton.
type Entry struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
	Size int64  `json:"size"`
	Exec bool   `json:"exec"`
	data []byte
}

// clean checks an entry's name and returns it relative to the home folder.
func clean(name string) (string, error) {
	n := strings.Trim(strings.ReplaceAll(name, `\`, "/"), "/")
	n = strings.TrimPrefix(n, "./")
	if n == "" || n == "." {
		return "", nil
	}
	if !fs.ValidPath(n) {
		return "", invalid("the entry %q leaves the home folder", name)
	}
	parts := strings.Split(n, "/")
	if reserved[parts[0]] {
		return "", invalid("%q is managed by the panel; leave it out", parts[0])
	}
	if len(parts) > MaxDepth {
		return "", invalid("%q is more than %d folders deep", n, MaxDepth)
	}
	return n, nil
}

type collector struct {
	entries map[string]*Entry
	bytes   int64
}

func (c *collector) add(name string, dir bool, mode fs.FileMode, r io.Reader) error {
	p, err := clean(name)
	if err != nil || p == "" {
		return err
	}
	if len(c.entries) >= MaxEntries {
		return invalid("more than %d files and folders", MaxEntries)
	}
	// Parents are folders.
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if e, ok := c.entries[d]; ok && !e.Dir {
			return invalid("%q is both a file and a folder", d)
		}
		if _, ok := c.entries[d]; !ok {
			c.entries[d] = &Entry{Path: d, Dir: true}
		}
	}
	if old, ok := c.entries[p]; ok && (old.Dir != dir || !dir) {
		return invalid("%q is in the archive twice", p)
	}
	if dir {
		c.entries[p] = &Entry{Path: p, Dir: true}
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r, MaxBytes-c.bytes+1))
	if err != nil {
		return invalid("reading %q: %v", p, err)
	}
	if c.bytes += int64(len(b)); c.bytes > MaxBytes {
		return invalid("it unpacks to more than %d MB", MaxBytes>>20)
	}
	c.entries[p] = &Entry{Path: p, Size: int64(len(b)), Exec: mode&0o111 != 0, data: b}
	return nil
}

// Normalize checks an uploaded archive (zip, or tar optionally gzipped) and
// returns the canonical tar.gz and its entries. Links, devices and anything
// but folders and regular files are left out.
func Normalize(data []byte) ([]byte, []Entry, error) {
	if len(data) > MaxUpload {
		return nil, nil, invalid("the archive is over %d MB", MaxUpload>>20)
	}
	c := &collector{entries: map[string]*Entry{}}
	var err error
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte("PK\x05\x06")):
		err = c.zip(data)
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		var gz *gzip.Reader
		if gz, err = gzip.NewReader(bytes.NewReader(data)); err == nil {
			err = c.tar(gz)
		}
	default:
		err = c.tar(bytes.NewReader(data))
	}
	if err != nil {
		if errors.Is(err, ErrInvalid) {
			return nil, nil, err
		}
		return nil, nil, invalid("not a .zip, .tar or .tar.gz archive (%v)", err)
	}
	if len(c.entries) == 0 {
		return nil, nil, invalid("the archive is empty")
	}
	out := c.sorted()
	packed, err := pack(out)
	if err != nil {
		return nil, nil, err
	}
	if len(packed) > MaxPacked {
		return nil, nil, invalid("packed, it is over %d MB", MaxPacked>>20)
	}
	return packed, strip(out), nil
}

func (c *collector) sorted() []Entry {
	out := make([]Entry, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func strip(es []Entry) []Entry {
	for i := range es {
		es[i].data = nil
	}
	return es
}

func (c *collector) zip(data []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		m := f.Mode()
		switch {
		case m.IsDir():
			err = c.add(f.Name, true, 0, nil)
		case m.IsRegular():
			var rc io.ReadCloser
			if rc, err = f.Open(); err == nil {
				err = c.add(f.Name, false, m, rc)
				rc.Close()
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) tar(r io.Reader) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = c.add(h.Name, true, 0, nil)
		case tar.TypeReg:
			err = c.add(h.Name, false, fs.FileMode(h.Mode&0o777), tr) //nolint:gosec // G115: masked
		}
		if err != nil {
			return err
		}
	}
}

func pack(es []Entry) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	epoch := time.Unix(0, 0)
	for _, e := range es {
		h := &tar.Header{Name: e.Path, Mode: 0o644, ModTime: epoch, Typeflag: tar.TypeReg, Size: e.Size}
		if e.Exec {
			h.Mode = 0o755
		}
		if e.Dir {
			h.Name, h.Mode, h.Typeflag, h.Size = e.Path+"/", 0o755, tar.TypeDir, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if !e.Dir {
			if _, err := tw.Write(e.data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Read returns the entries of a canonical skeleton, with their contents, in
// order (parents first). It checks everything again: the agent does not
// trust the panel.
func Read(packed []byte) ([]Entry, error) {
	if len(packed) > MaxPacked {
		return nil, invalid("over %d MB", MaxPacked>>20)
	}
	gz, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return nil, invalid("%v", err)
	}
	c := &collector{entries: map[string]*Entry{}}
	if err := c.tar(gz); err != nil {
		if errors.Is(err, ErrInvalid) {
			return nil, err
		}
		return nil, invalid("%v", err)
	}
	return c.sorted(), nil
}

// Data is a file entry's content (from Read).
func (e *Entry) Data() []byte { return e.data }

// List returns a canonical skeleton's entries without contents.
func List(packed []byte) ([]Entry, error) {
	es, err := Read(packed)
	return strip(es), err
}
