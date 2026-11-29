package agent

import (
	"context"
	"path/filepath"
)

// ~user URLs (ADM-WEB-10, ADR-0051): http(s)://<server name>/~user/ shows
// the account's public_html before its domain points here. Only static
// files: the server's own host has no PHP handler, so scripts and dot files
// are refused rather than shown as source. Symlinks are followed only when
// the link and its target have the same owner, as on the account's sites.
// Each account's vhost file enables its own user (when it may) and turns
// ~user off inside its virtual hosts.
const (
	// UserDirConf is included at the top of xcp.conf (server level).
	UserDirConf = "userdir.conf"
	// UserDirHostConf is included in the server name's HTTPS host, after
	// its "deny everything" rule.
	UserDirHostConf = "userdir-host.conf"
	// UserDirModule is Apache's mod_userdir.
	UserDirModule = "/usr/lib/apache2/modules/mod_userdir.so"
)

// userDirRules allow /~user/ and refuse scripts and dot files under it.
const userDirRules = `<LocationMatch "^/~[a-z][a-z0-9]{0,15}(/|$)">
    Require all granted
</LocationMatch>
<LocationMatch "(?i)^/~[^/]+/(.*/)?(\.|[^/]*\.(php[0-9]*|phtml|pht|phar|inc|cgi|pl|py|sh|sql|bak|log|ini)(/|$))">
    Require all denied
</LocationMatch>
`

func (w *Web) userDirConf() string {
	return "# Managed by XCP: ~user URLs (ADM-WEB-10, ADR-0051). Do not edit.\n" +
		"<IfModule !mod_userdir.c>\n    LoadModule userdir_module " + UserDirModule + "\n</IfModule>\n" +
		"UserDir public_html\n" +
		"UserDir disabled\n" +
		"<Directory \"" + w.HomesRoot + "/*/public_html\">\n" +
		"    Options SymLinksIfOwnerMatch\n" +
		"</Directory>\n" +
		userDirRules
}

// SetUserDir turns ~user URLs on or off for the server: it writes or
// removes the two files, checks Apache's configuration and reloads it.
// Accounts get their own line when their sites are applied again.
func (w *Web) SetUserDir(ctx context.Context, on bool) (bool, error) {
	dir := filepath.Dir(w.VhostDir)
	files := []managedFile{
		{dir: dir, name: UserDirConf, unit: apacheUnit},
		{dir: dir, name: UserDirHostConf, unit: apacheUnit},
	}
	if on {
		files[0].content = []byte(w.userDirConf())
		files[1].content = []byte("# Managed by XCP: ~user URLs on the server's own name (ADR-0051).\n" + userDirRules)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.write(ctx, files, w.PHPVersions())
}
