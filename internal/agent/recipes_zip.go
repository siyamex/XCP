package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// Archive kinds a recipe may pin. gzip is unpacked by tar itself; bzip2 and zip are read here and handed to the same tar as a plain tar stream, so
// every kind goes through one hardened extraction (a tar running as the account with --no-same-owner, and refusing .., absolute and linked paths)
// and no other program is needed on the server.
const (
	kindTarGz  = "tar.gz"
	kindTarBz2 = "tar.bz2"
	kindZip    = "zip"
)

const (
	// RecipeMaxUnpacked bounds what a zip may expand to, by the sizes it declares and by what is copied (a zip bomb).
	RecipeMaxUnpacked = 2 << 30
	recipeMaxEntries  = 200_000
)

func archiveKind(urlPath string) string {
	switch {
	case strings.HasSuffix(urlPath, ".tar.gz"), strings.HasSuffix(urlPath, ".tgz"):
		return kindTarGz
	case strings.HasSuffix(urlPath, ".tar.bz2"), strings.HasSuffix(urlPath, ".tbz2"):
		return kindTarBz2
	case strings.HasSuffix(urlPath, ".zip"):
		return kindZip
	}
	return ""
}

// plainTar returns the archive as an uncompressed tar stream, and whether tar must gunzip it (only for .tar.gz, left to tar).
func plainTar(file, kind string) (rc io.ReadCloser, gunzip bool, err error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, false, err
	}
	switch kind {
	case kindTarBz2:
		return struct {
			io.Reader
			io.Closer
		}{io.LimitReader(bzip2.NewReader(f), RecipeMaxUnpacked), f}, false, nil
	case kindZip:
		pr, pw := io.Pipe()
		go func() {
			defer f.Close()
			pw.CloseWithError(zipToTar(f, pw))
		}()
		return pr, false, nil
	}
	return f, true, nil
}

// zipToTar writes the zip's files and folders as a tar. Links are refused (a zip with a symlink is not one of ours to unpack), as are more than
// recipeMaxEntries members or more than RecipeMaxUnpacked bytes.
func zipToTar(f *os.File, w io.Writer) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("zip: %w", err)
	}
	if len(zr.File) > recipeMaxEntries {
		return errors.New("zip: too many files")
	}
	var total uint64
	for _, m := range zr.File {
		total += m.UncompressedSize64
	}
	if total > RecipeMaxUnpacked {
		return fmt.Errorf("zip: unpacks to %d MB, more than %d MB", total>>20, RecipeMaxUnpacked>>20)
	}
	tw := tar.NewWriter(w)
	for _, m := range zr.File {
		mode := m.Mode()
		switch {
		case mode&fs.ModeSymlink != 0, mode&fs.ModeDevice != 0, mode&fs.ModeNamedPipe != 0, mode&fs.ModeSocket != 0:
			return fmt.Errorf("zip: %s is a link or special file", m.Name)
		case m.FileInfo().IsDir():
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: strings.TrimSuffix(m.Name, "/") + "/", Mode: 0o755, ModTime: m.Modified}); err != nil {
				return err
			}
			continue
		}
		perm := int64(mode.Perm()) & 0o755 // never group or world writable, whatever the zip says; no setuid
		if perm == 0 {
			perm = 0o644
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: m.Name, Mode: perm, Size: int64(m.UncompressedSize64), ModTime: m.Modified}); err != nil { //nolint:gosec // G115: bounded by RecipeMaxUnpacked
			return err
		}
		rc, err := m.Open()
		if err != nil {
			return fmt.Errorf("zip: %s: %w", m.Name, err)
		}
		n, err := io.Copy(tw, io.LimitReader(rc, int64(m.UncompressedSize64)+1)) //nolint:gosec // G115: bounded
		rc.Close()
		if err != nil {
			return fmt.Errorf("zip: %s: %w", m.Name, err)
		}
		if uint64(n) != m.UncompressedSize64 { //nolint:gosec // G115: n >= 0
			return fmt.Errorf("zip: %s is not the size it declares", m.Name)
		}
	}
	return tw.Close()
}
