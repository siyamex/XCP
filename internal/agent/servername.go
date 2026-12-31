package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/siyamex/XCP/internal/fsx"
)

var serverNameRe = regexp.MustCompile(`<VirtualHost \*:443>\n    ServerName (\S+)\n`)

// RenameServer puts name in place of the server's old one in the site file the installer writes. Only the forms used there are
// replaced: the name of a customer's site may contain the server's.
func RenameServer(conf []byte, name string) []byte {
	m := serverNameRe.FindSubmatch(conf)
	if m == nil {
		return conf
	}
	was, low := string(m[1]), strings.ToLower(string(m[1]))
	return []byte(strings.NewReplacer(
		"    ServerName "+was+"\n", "    ServerName "+name+"\n",
		"== '"+low+"'", "== '"+name+"'",
		" ="+low+" [NC]", " ="+name+" [NC]",
		"!= '"+was+"'", "!= '"+name+"'",
		"https://"+was+"%", "https://"+name+"%",
	).Replace(string(conf)))
}

// SetServerName makes Apache's own site (home page, phpMyAdmin, Adminer, webmail) answer on the server's new name (ADR-0259). The
// old file comes back if Apache refuses the new one.
func (w *Web) SetServerName(ctx context.Context, name string) error {
	dir := filepath.Join(filepath.Dir(filepath.Dir(w.VhostDir)), "sites-available")
	w.mu.Lock()
	defer w.mu.Unlock()
	root, err := fsx.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil // no web server here
	}
	if err != nil {
		return err
	}
	defer root.Close()
	conf, err := root.ReadFile("xcp.conf", 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = w.write(ctx, []managedFile{{dir: dir, name: "xcp.conf", content: RenameServer(conf, name), unit: apacheUnit}}, w.PHPVersions())
	return err
}
