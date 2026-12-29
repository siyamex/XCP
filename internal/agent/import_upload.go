package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Getting backups into the import folder (ADM-MIG-06): uploaded in chunks
// from the browser, or downloaded from a URL. Partial files are hidden
// (".upload-<id>", ".fetch-<random>") until they are complete.
const (
	ImportChunkMax   = 8 << 20
	ImportMaxSize    = 200 << 30
	importStaleAfter = 24 * time.Hour
	importFetchTime  = 12 * time.Hour
)

var uploadIDRe = regexp.MustCompile(`^[0-9A-Z]{26}$`)

func checkUploadID(id string) error {
	if !uploadIDRe.MatchString(id) {
		return invalid("bad upload id %q", id)
	}
	return nil
}

func (a *Accounts) uploadPath(id string) string {
	return filepath.Join(a.importDir(), ".upload-"+id)
}

// ImportUploadWrite appends a chunk to an upload; offset must be its
// current size, which it returns either way (to resume after a failure).
func (a *Accounts) ImportUploadWrite(id string, offset int64, data []byte) (int64, error) {
	if err := checkUploadID(id); err != nil {
		return 0, err
	}
	if len(data) > ImportChunkMax {
		return 0, invalid("a chunk is at most %d MB", ImportChunkMax>>20)
	}
	if err := os.MkdirAll(a.importDir(), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(a.uploadPath(id), os.O_WRONLY|os.O_CREATE|syscallNoFollow, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !fi.Mode().IsRegular() {
		return 0, invalid("the upload is not a file")
	}
	if fi.Size() != offset {
		return fi.Size(), invalid("the upload has %d bytes, not %d: go on from there", fi.Size(), offset)
	}
	if offset+int64(len(data)) > ImportMaxSize {
		return fi.Size(), invalid("a backup is at most %d GB", ImportMaxSize>>30)
	}
	if _, err := f.WriteAt(data, offset); err != nil {
		return fi.Size(), err
	}
	return offset + int64(len(data)), f.Sync()
}

// ImportUploadFinish gives a complete upload its name.
func (a *Accounts) ImportUploadFinish(id, name string) (int64, error) {
	if err := errors.Join(checkUploadID(id), CheckImportFile(name)); err != nil {
		return 0, err
	}
	return a.place(a.uploadPath(id), name)
}

// place moves a complete partial file to its name, never over another.
func (a *Accounts) place(partial, name string) (int64, error) {
	fi, err := os.Lstat(partial)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, invalid("nothing was uploaded")
	}
	dst := filepath.Join(a.importDir(), name)
	if _, err := os.Lstat(dst); err == nil {
		return 0, invalid("%s exists already: delete it first or choose another name", name)
	}
	if err := os.Link(partial, dst); err != nil { // fails if dst appeared meanwhile
		return 0, err
	}
	_ = os.Remove(partial)
	return fi.Size(), nil
}

// ImportUploadAbort drops an upload.
func (a *Accounts) ImportUploadAbort(id string) error {
	if err := checkUploadID(id); err != nil {
		return err
	}
	if err := os.Remove(a.uploadPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ImportDelete removes a backup from the import folder.
func (a *Accounts) ImportDelete(name string) error {
	if err := CheckImportFile(name); err != nil {
		return err
	}
	p := filepath.Join(a.importDir(), name)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return invalid("no backup %s", name)
	}
	return os.Remove(p)
}

// cleanImportDir removes partial files left for a day.
func (a *Accounts) cleanImportDir() {
	ents, err := os.ReadDir(a.importDir())
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), ".upload-") && !strings.HasPrefix(e.Name(), ".fetch-") {
			continue
		}
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > importStaleAfter {
			_ = os.Remove(filepath.Join(a.importDir(), e.Name()))
		}
	}
}

// CheckFetchURL checks an address to download a backup from.
func CheckFetchURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(s) > 2000 || strings.ContainsAny(s, " \r\n\x00") {
		return invalid("%q: an http or https address", s)
	}
	return nil
}

// ImportFetch downloads a backup into the import folder.
func (a *Accounts) ImportFetch(ctx context.Context, rawURL, name string) (int64, error) {
	if err := errors.Join(CheckFetchURL(rawURL), CheckImportFile(name)); err != nil {
		return 0, err
	}
	if _, err := os.Lstat(filepath.Join(a.importDir(), name)); err == nil {
		return 0, invalid("%s exists already: delete it first or choose another name", name)
	}
	if err := os.MkdirAll(a.importDir(), 0o700); err != nil {
		return 0, err
	}
	dctx, cancel := context.WithTimeout(ctx, importFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "XCP importer")
	// Some servers label a .tar.gz as gzip encoding; without this Go would unpack it on the way.
	req.Header.Set("Accept-Encoding", "identity")
	client := a.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download: %s", res.Status)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	partial := filepath.Join(a.importDir(), ".fetch-"+hex.EncodeToString(b))
	f, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(res.Body, ImportMaxSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > ImportMaxSize {
		err = invalid("a backup is at most %d GB", ImportMaxSize>>30)
	}
	if err != nil {
		_ = os.Remove(partial)
		return 0, err
	}
	size, err := a.place(partial, name)
	if err != nil {
		_ = os.Remove(partial)
	}
	return size, err
}
