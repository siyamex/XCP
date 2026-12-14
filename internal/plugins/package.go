// Package plugins is the plugin manager (ADM-DEV-03, ADR-0115). A plugin is a bundle of static web files with a
// manifest; the panel shows its pages in a sandboxed frame that cannot reach the panel's cookies, pages or API. A plugin
// runs no code on the server.
package plugins

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/store"
)

// Bounds of a plugin.
const (
	ManifestName   = "plugin.json"
	SDKName        = "xcp-sdk.js" // served by the panel; a plugin cannot bring one
	MaxArchive     = 5 << 20
	MaxUnpacked    = 20 << 20
	MaxFile        = 10 << 20
	MaxFiles       = 500
	MaxEntries     = 5
	maxPathLen     = 200
	maxLabel       = 40
	maxDescription = 300
)

var (
	idRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	versionRe = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
	nameRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	roles     = []string{store.RoleAdmin, store.RoleReseller, store.RoleUser}
	// allowedExt are the kinds of file a plugin may hold: web files and their images and fonts, no server-side code.
	allowedExt = map[string]string{
		".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
		".css": "text/css; charset=utf-8", ".json": "application/json", ".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8",
		".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml", ".ico": "image/x-icon",
		".woff": "font/woff", ".woff2": "font/woff2", ".ttf": "font/ttf", ".map": "application/json",
	}
)

// Entry is a page of a plugin in the menu.
type Entry struct {
	Label string   `json:"label"`
	Path  string   `json:"path"`  // a file of the bundle
	Roles []string `json:"roles"` // who sees it: admin, reseller, user
}

// Manifest is plugin.json.
type Manifest struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Version     string  `json:"version"`
	Description string  `json:"description"`
	Author      string  `json:"author"`
	Entries     []Entry `json:"entries"`
}

// ErrInvalid is returned for a bundle that is not acceptable; the text says why.
var ErrInvalid = errors.New("not a usable plugin")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// cleanName checks a name in an archive or a manifest path: relative, no climbing, plain characters.
func cleanName(name string) (string, error) {
	n := strings.TrimPrefix(name, "./")
	n = strings.TrimSuffix(n, "/")
	if n == "" || len(n) > maxPathLen || strings.HasPrefix(n, "/") || strings.ContainsAny(n, "\\\x00") || !utf8.ValidString(n) {
		return "", invalid("the name %q is not allowed", name)
	}
	for _, part := range strings.Split(n, "/") {
		if part == "" || part == "." || part == ".." || !nameRe.MatchString(part) {
			return "", invalid("the name %q is not allowed", name)
		}
	}
	return n, nil
}

// ContentType is the type a file of a plugin is served as; false for a kind that is not allowed.
func ContentType(name string) (string, bool) {
	t, ok := allowedExt[strings.ToLower(path.Ext(name))]
	return t, ok
}

// CompareVersions orders two versions a.b.c: -1, 0 or 1.
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range 3 {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// CheckManifest validates a manifest against the files of the bundle (files: names that are there).
func CheckManifest(m *Manifest, files map[string]bool) error {
	if !idRe.MatchString(m.ID) {
		return invalid("id is lowercase letters, digits and dashes, starting with a letter (2 to 31 characters)")
	}
	if !versionRe.MatchString(m.Version) {
		return invalid("version is three numbers like 1.2.0")
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" || utf8.RuneCountInString(m.Name) > maxLabel || strings.ContainsAny(m.Name, "\r\n") {
		return invalid("name is required, up to %d characters on one line", maxLabel)
	}
	if utf8.RuneCountInString(m.Description) > maxDescription || utf8.RuneCountInString(m.Author) > maxLabel {
		return invalid("description is at most %d characters and author %d", maxDescription, maxLabel)
	}
	if len(m.Entries) == 0 || len(m.Entries) > MaxEntries {
		return invalid("entries: 1 to %d pages", MaxEntries)
	}
	for i := range m.Entries {
		e := &m.Entries[i]
		e.Label = strings.TrimSpace(e.Label)
		if e.Label == "" || utf8.RuneCountInString(e.Label) > maxLabel || strings.ContainsAny(e.Label, "\r\n") {
			return invalid("every page needs a label of up to %d characters", maxLabel)
		}
		p, err := cleanName(e.Path)
		if err != nil {
			return err
		}
		if !files[p] || !strings.HasSuffix(strings.ToLower(p), ".html") {
			return invalid("the page %q is not an .html file of the bundle", e.Path)
		}
		e.Path = p
		if len(e.Roles) == 0 {
			return invalid("the page %q is for no one: give its roles", e.Label)
		}
		for _, r := range e.Roles {
			if !contains(roles, r) {
				return invalid("%q is not a role (admin, reseller, user)", r)
			}
		}
	}
	return nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Unpack reads a .tar.gz bundle into dest (an empty folder) and returns its checked manifest. Only regular files and
// folders of the allowed kinds are taken; a link, a device, a name that climbs, too many files or too much data refuses the bundle.
func Unpack(r io.Reader, dest string) (*Manifest, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, invalid("not a gzip file")
	}
	defer zr.Close()
	root, err := os.OpenRoot(dest) // not fsx: the panel's sandbox has no openat2; os.Root refuses links and climbing too
	if err != nil {
		return nil, err
	}
	defer root.Close()
	tr := tar.NewReader(zr)
	files := map[string]bool{}
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid("the archive cannot be read")
		}
		name, err := cleanName(h.Name)
		if err != nil {
			return nil, err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return nil, err
			}
			continue
		case tar.TypeReg:
		default:
			return nil, invalid("%q is a link or a special file", h.Name)
		}
		if name == SDKName {
			return nil, invalid("%s is provided by the panel", SDKName)
		}
		if _, ok := ContentType(name); !ok && name != ManifestName {
			return nil, invalid("%q is not a kind of file a plugin may hold", name)
		}
		if len(files) >= MaxFiles {
			return nil, invalid("more than %d files", MaxFiles)
		}
		if h.Size > MaxFile || total+h.Size > MaxUnpacked {
			return nil, invalid("the bundle is too big (%d MB unpacked at most)", MaxUnpacked>>20)
		}
		if dir := path.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return nil, err
			}
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if errors.Is(err, fs.ErrExist) {
				return nil, invalid("%q is in the archive twice", name)
			}
			return nil, err
		}
		n, err := io.Copy(f, io.LimitReader(tr, h.Size+1))
		f.Close()
		if err != nil || n != h.Size {
			return nil, invalid("%q is cut short", name)
		}
		total += n
		files[name] = true
	}
	mf, err := root.Open(ManifestName)
	if err != nil {
		return nil, invalid("there is no %s at the top of the bundle", ManifestName)
	}
	raw, err := io.ReadAll(io.LimitReader(mf, 64<<10))
	mf.Close()
	if err != nil {
		return nil, invalid("%s cannot be read", ManifestName)
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, invalid("%s: %v", ManifestName, err)
	}
	if err := CheckManifest(&m, files); err != nil {
		return nil, err
	}
	return &m, nil
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }
