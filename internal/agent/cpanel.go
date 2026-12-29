package agent

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
	"go.yaml.in/yaml/v3"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/fsx"
)

// Importing cPanel backups (ADM-MIG-01, ADR-0062).
const (
	ImportDir         = "/var/backups/xcp-import"
	importSmallMax    = 4 << 20
	importMaxEntries  = 5_000_000
	importMaxWarnings = 200
)

// CPDomain is a domain of a cPanel account besides the main one.
type CPDomain struct {
	Name    string
	Kind    string // addon, sub or alias
	DocRoot string // relative to the home; addon and sub
	Parent  string // sub: the domain it is under
}

// CPGrant gives a database user privileges on a database.
type CPGrant struct {
	Database   string
	Privileges []string // ["ALL"] or names
}

// CPDBUser is a database user with MariaDB's native hash.
type CPDBUser struct {
	Name   string
	Hash   string // "*HEX"; "" when the backup has none
	Grants []CPGrant
}

// CPMailbox is a mailbox with its crypt hash.
type CPMailbox struct {
	Domain, Local, Hash string
	QuotaMB             int64
}

// CPForwarder forwards an address to others.
type CPForwarder struct {
	Domain, Local string
	To            []string
}

// CPManifest is what a cPanel backup holds.
type CPManifest struct {
	Source       string // cpanel or directadmin
	MainDocRoot  string // "": XCP's public_html
	User         string
	MainDomain   string
	Email        string
	Plan         string
	Domains      []CPDomain
	Databases    []string // full names, as in the backup
	DBUsers      []CPDBUser
	Mailboxes    []CPMailbox
	Forwarders   []CPForwarder
	Cron         []string // "<5 fields> <command>"
	HomeBytes    int64
	Warnings     []string
	top, homeTar string // the archive's top folder; the nested home tar's entry ("" when homedir/ entries)
}

func (m *CPManifest) warn(format string, args ...any) {
	if len(m.Warnings) < importMaxWarnings {
		m.Warnings = append(m.Warnings, fmt.Sprintf(format, args...))
	}
}

var importFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}\.(tar\.gz|tgz|tar\.zst|tar)$`)

// CheckImportFile checks a file name in the import folder.
func CheckImportFile(name string) error {
	if !importFileRe.MatchString(name) || strings.HasPrefix(name, ".") {
		return invalid("%q: a .tar.gz, .tar.zst or .tar file in %s", name, ImportDir)
	}
	return nil
}

// ImportFile is a backup waiting in the import folder.
type ImportFile struct {
	Name     string
	Size     int64
	Modified time.Time
}

func (a *Accounts) importDir() string {
	if a.ImportDir != "" {
		return a.ImportDir
	}
	return ImportDir
}

// ImportFiles lists the backups in the import folder.
func (a *Accounts) ImportFiles() ([]ImportFile, error) {
	if err := os.MkdirAll(a.importDir(), 0o700); err != nil {
		return nil, err
	}
	a.cleanImportDir()
	ents, err := os.ReadDir(a.importDir())
	if err != nil {
		return nil, err
	}
	var out []ImportFile
	for _, e := range ents {
		if !e.Type().IsRegular() || CheckImportFile(e.Name()) != nil {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, ImportFile{Name: e.Name(), Size: fi.Size(), Modified: fi.ModTime()})
		}
	}
	return out, nil
}

// openImport opens a backup of the import folder as a tar stream.
func (a *Accounts) openImport(name string) (*tar.Reader, func(), error) {
	if err := CheckImportFile(name); err != nil {
		return nil, nil, err
	}
	root, err := fsx.OpenRoot(a.importDir())
	if err != nil {
		return nil, nil, err
	}
	f, err := root.Open(name)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	if strings.HasSuffix(name, ".tar.zst") {
		zr, err := zstd.NewReader(bufio.NewReaderSize(f, 1<<20), zstd.WithDecoderMaxMemory(256<<20))
		if err != nil {
			f.Close()
			root.Close()
			return nil, nil, invalid("%s is not a zstd file: %v", name, err)
		}
		return tar.NewReader(zr), func() { zr.Close(); f.Close(); root.Close() }, nil
	}
	if strings.HasSuffix(name, ".tar") {
		return tar.NewReader(bufio.NewReaderSize(f, 1<<20)), func() { f.Close(); root.Close() }, nil
	}
	zr, err := gzip.NewReader(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		f.Close()
		root.Close()
		return nil, nil, invalid("%s is not a gzip file: %v", name, err)
	}
	return tar.NewReader(zr), func() { zr.Close(); f.Close(); root.Close() }, nil
}

func readSmall(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, importSmallMax+1))
	if err != nil {
		return nil, err
	}
	if len(b) > importSmallMax {
		return nil, errors.New("too big")
	}
	return b, nil
}

// cpRel is an entry's path below the archive's top folder.
func cpRel(name string) (top, rel string) {
	name = strings.TrimPrefix(path.Clean("/"+name), "/")
	top, rel, _ = strings.Cut(name, "/")
	return top, rel
}

var (
	grantUserRe  = regexp.MustCompile(`(?i)^(?:GRANT USAGE ON \*\.\* TO|CREATE USER(?: IF NOT EXISTS)?) '([^']+)'@'([^']+)'.*?(?:PASSWORD|AS) '(\*[0-9A-Fa-f]{40})'`)
	grantDBRe    = regexp.MustCompile("(?i)^GRANT (.+?) ON `([^`]+)`\\.\\* TO '([^']+)'@'([^']+)'")
	cronFieldsRe = regexp.MustCompile(`^(@\w+|(?:\S+\s+){4}\S+)\s+(.+)$`)
)

type cpUserdata struct {
	MainDomain    string            `yaml:"main_domain"`
	AddonDomains  map[string]string `yaml:"addon_domains"`
	ParkedDomains []string          `yaml:"parked_domains"`
	SubDomains    []string          `yaml:"sub_domains"`
	DocumentRoot  string            `yaml:"documentroot"`
}

// homeRel turns an absolute cPanel path into one relative to the home.
func homeRel(user, p string) (string, bool) {
	for _, prefix := range []string{"/home/" + user + "/", "/home2/" + user + "/", "/usr/home/" + user + "/"} {
		if rest, ok := strings.CutPrefix(p, prefix); ok && rest != "" && path.Clean(rest) == rest && !strings.HasPrefix(rest, "..") {
			return rest, true
		}
	}
	return "", false
}

// InspectCPanel reads a cPanel backup of the import folder.
func (a *Accounts) InspectCPanel(_ context.Context, name string) (CPManifest, error) {
	tr, closeArchive, err := a.openImport(name)
	if err != nil {
		return CPManifest{}, err
	}
	defer closeArchive()
	m := CPManifest{}
	userdata := map[string]cpUserdata{}
	shadow := map[string]map[string]string{} // domain -> local -> hash
	quotas := map[string]map[string]int64{}
	var mysqlSQL []byte
	homeEntries := false
	small := func(r io.Reader, what string) []byte {
		b, err := readSmall(r)
		if err != nil {
			m.warn("%s could not be read: %v", what, err)
		}
		return b
	}
	mailEtc := func(rel string, r io.Reader) {
		// etc/<domain>/shadow and etc/<domain>/quota
		parts := strings.Split(rel, "/")
		if len(parts) != 3 || parts[0] != "etc" {
			return
		}
		dom, file := parts[1], parts[2]
		switch file {
		case "shadow":
			for line := range strings.SplitSeq(string(small(r, rel)), "\n") {
				f := strings.Split(line, ":")
				if len(f) >= 2 && f[0] != "" {
					if shadow[dom] == nil {
						shadow[dom] = map[string]string{}
					}
					shadow[dom][f[0]] = f[1]
				}
			}
		case "quota":
			for line := range strings.SplitSeq(string(small(r, rel)), "\n") {
				local, n, ok := strings.Cut(line, ":")
				if v, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); ok && err == nil {
					if quotas[dom] == nil {
						quotas[dom] = map[string]int64{}
					}
					quotas[dom][local] = v / (1 << 20)
				}
			}
		}
	}
	for n := 0; ; n++ {
		if n > importMaxEntries {
			return m, invalid("the backup has too many entries")
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, invalid("the backup is damaged: %v", err)
		}
		top, rel := cpRel(hdr.Name)
		if m.top == "" {
			m.top = top
		}
		if top != m.top || hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir {
			continue
		}
		switch {
		case strings.HasPrefix(rel, "cp/") && hdr.Typeflag == tar.TypeReg:
			m.User = path.Base(rel)
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				k, v, _ := strings.Cut(line, "=")
				switch k {
				case "DNS":
					m.MainDomain = strings.ToLower(strings.TrimSpace(v))
				case "CONTACTEMAIL":
					m.Email = strings.TrimSpace(v)
				case "PLAN":
					m.Plan = strings.TrimSpace(v)
				}
			}
		case strings.HasPrefix(rel, "userdata/") && hdr.Typeflag == tar.TypeReg:
			base := path.Base(rel)
			if strings.Contains(base, ".cache") || strings.HasSuffix(base, ".json") || strings.Contains(base, "_SSL") {
				continue
			}
			var u cpUserdata
			if err := yaml.Unmarshal(small(tr, rel), &u); err == nil {
				userdata[base] = u
			}
		case rel == "mysql.sql":
			mysqlSQL = small(tr, rel)
		case strings.HasPrefix(rel, "mysql/") && strings.HasSuffix(rel, ".sql") && hdr.Typeflag == tar.TypeReg:
			db := strings.TrimSuffix(path.Base(rel), ".sql")
			m.Databases = append(m.Databases, db)
		case strings.HasPrefix(rel, "va/") && hdr.Typeflag == tar.TypeReg:
			dom := path.Base(rel)
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				addr, dest, ok := strings.Cut(line, ":")
				addr, dest = strings.TrimSpace(addr), strings.TrimSpace(dest)
				if !ok || addr == "" {
					continue
				}
				local, d, _ := strings.Cut(addr, "@")
				if local == "*" {
					m.warn("the catch-all of %s (%s) is not imported", dom, dest)
					continue
				}
				var to []string
				for t := range strings.SplitSeq(dest, ",") {
					t = strings.TrimSpace(t)
					if strings.Count(t, "@") == 1 && !strings.ContainsAny(t, " |:\"") {
						to = append(to, t)
					} else if t != "" {
						m.warn("forwarder %s to %q is not imported", addr, t)
					}
				}
				if len(to) > 0 {
					if d == "" {
						d = dom
					}
					m.Forwarders = append(m.Forwarders, CPForwarder{Domain: d, Local: local, To: to})
				}
			}
		case strings.HasPrefix(rel, "cron/") && hdr.Typeflag == tar.TypeReg:
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				line = strings.TrimSpace(line)
				switch {
				case line == "" || strings.HasPrefix(line, "#"):
				case regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`).MatchString(line):
					m.warn("cron setting %q is not imported", line)
				case cronFieldsRe.MatchString(line):
					m.Cron = append(m.Cron, line)
				}
			}
		case rel == "homedir.tar" && hdr.Typeflag == tar.TypeReg:
			m.homeTar = hdr.Name
			m.HomeBytes = hdr.Size
			inner := tar.NewReader(tr)
			for {
				ih, err := inner.Next()
				if err != nil {
					break
				}
				if ih.Typeflag == tar.TypeReg {
					mailEtc(strings.TrimPrefix(path.Clean("/"+ih.Name), "/"), inner)
				}
			}
		case strings.HasPrefix(rel, "homedir/"):
			homeEntries = true
			m.HomeBytes += hdr.Size
			if hdr.Typeflag == tar.TypeReg {
				mailEtc(strings.TrimPrefix(rel, "homedir/"), tr)
			}
		case strings.HasPrefix(rel, "dnszones/") && hdr.Typeflag == tar.TypeReg:
			m.warn("DNS zone %s is not imported: XCP makes its own", strings.TrimSuffix(path.Base(rel), ".db"))
		case strings.HasPrefix(rel, "sslcerts/") && hdr.Typeflag == tar.TypeReg:
			m.warn("SSL certificate %s is not imported: AutoSSL issues new ones", path.Base(rel))
		case strings.HasPrefix(rel, "vf/") && hdr.Typeflag == tar.TypeReg && hdr.Size > 0:
			m.warn("the mail filters of %s are not imported", path.Base(rel))
		case strings.HasPrefix(rel, "psql/") && hdr.Typeflag == tar.TypeReg:
			m.warn("PostgreSQL dump %s is not imported", path.Base(rel))
		case strings.HasPrefix(rel, "proftpdpasswd") && hdr.Size > 0:
			m.warn("FTP accounts are not imported")
		}
	}
	if m.User == "" || m.MainDomain == "" {
		return m, invalid("this is not a cPanel backup: no cp/<user> file with the main domain")
	}
	if !homeEntries && m.homeTar == "" {
		m.warn("the backup has no home folder")
	}
	m.domains(userdata)
	m.mailboxes(shadow, quotas)
	m.dbUsers(string(mysqlSQL))
	return m, nil
}

func (m *CPManifest) domains(userdata map[string]cpUserdata) {
	main := userdata["main"]
	addonSub := map[string]bool{}
	for addon, sub := range main.AddonDomains {
		addonSub[sub] = true
		d := CPDomain{Name: strings.ToLower(addon), Kind: "addon"}
		if rel, ok := homeRel(m.User, userdata[sub].DocumentRoot); ok {
			d.DocRoot = rel
		}
		m.Domains = append(m.Domains, d)
	}
	for _, sub := range main.SubDomains {
		if addonSub[sub] {
			continue
		}
		parent := ""
		for _, cand := range append([]string{m.MainDomain}, slices.Collect(func(yield func(string) bool) {
			for a := range main.AddonDomains {
				if !yield(a) {
					return
				}
			}
		})...) {
			if strings.HasSuffix(sub, "."+cand) && len(cand) > len(parent) {
				parent = cand
			}
		}
		if parent == "" {
			m.warn("subdomain %s is under no domain of the account: not imported", sub)
			continue
		}
		d := CPDomain{Name: strings.ToLower(sub), Kind: "sub", Parent: parent}
		if rel, ok := homeRel(m.User, userdata[sub].DocumentRoot); ok {
			d.DocRoot = rel
		}
		m.Domains = append(m.Domains, d)
	}
	for _, p := range main.ParkedDomains {
		m.Domains = append(m.Domains, CPDomain{Name: strings.ToLower(p), Kind: "alias", Parent: m.MainDomain})
	}
	slices.SortFunc(m.Domains, func(a, b CPDomain) int {
		order := map[string]int{"addon": 0, "sub": 1, "alias": 2}
		if c := order[a.Kind] - order[b.Kind]; c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

var cryptHashRe = regexp.MustCompile(`^\$(1|5|6|2[aby])\$[./A-Za-z0-9$]{8,200}$`)

func (m *CPManifest) mailboxes(shadow map[string]map[string]string, quotas map[string]map[string]int64) {
	for _, dom := range sortedKeys(shadow) {
		for _, local := range sortedKeys(shadow[dom]) {
			h := shadow[dom][local]
			if !cryptHashRe.MatchString(h) {
				m.warn("mailbox %s@%s has no usable password: it gets a new one", local, dom)
				h = ""
			}
			m.Mailboxes = append(m.Mailboxes, CPMailbox{Domain: dom, Local: local, Hash: h, QuotaMB: quotas[dom][local]})
		}
	}
}

func (m *CPManifest) dbUsers(sql string) {
	users := map[string]*CPDBUser{}
	get := func(name string) *CPDBUser {
		if users[name] == nil {
			users[name] = &CPDBUser{Name: name}
		}
		return users[name]
	}
	for line := range strings.SplitSeq(sql, "\n") {
		line = strings.TrimSpace(line)
		if mm := grantUserRe.FindStringSubmatch(line); mm != nil {
			if mm[2] != "localhost" {
				continue
			}
			if mm[1] == m.User {
				continue // cPanel's own user of the account
			}
			get(mm[1]).Hash = strings.ToUpper(mm[3])
			continue
		}
		if mm := grantDBRe.FindStringSubmatch(line); mm != nil {
			privs, db, user, host := mm[1], strings.ReplaceAll(mm[2], `\_`, "_"), mm[3], mm[4]
			if host != "localhost" || user == m.User {
				continue
			}
			if strings.ContainsAny(db, "%\\") {
				m.warn("grant of %s on %s (a pattern) is not imported", user, db)
				continue
			}
			g := CPGrant{Database: db}
			if strings.Contains(strings.ToUpper(privs), "ALL PRIVILEGES") {
				g.Privileges = []string{PrivilegeAll}
			} else {
				for p := range strings.SplitSeq(privs, ",") {
					g.Privileges = append(g.Privileges, strings.ToUpper(strings.TrimSpace(p)))
				}
			}
			u := get(user)
			u.Grants = append(u.Grants, g)
		}
	}
	for _, name := range sortedKeys(users) {
		u := users[name]
		if u.Hash == "" {
			m.warn("database user %s has no password in the backup: it gets a new one", name)
		}
		m.DBUsers = append(m.DBUsers, *u)
	}
}

// cpSkipHome are the paths of a cPanel home that are cPanel's own.
func cpSkipHome(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	switch first {
	case "etc", ".cpanel", "tmp", "logs", "access-logs", ".trash", "ssl", ".cpaddons", ".htpasswds", ".lastlogin", ".contactemail",
		".cpanel-logs", "cpbackup-exclude.conf", ".spamassassin", ".cphorde", ".sqmaildata", "public_ftp", ".koality", "lscache", ".imunify_patch_id":
		return true
	}
	return strings.HasPrefix(first, ".cpanel") || strings.HasPrefix(first, "backup-") && strings.HasSuffix(first, ".tar.gz")
}

// cpMailPath maps a cPanel mail path to XCP's Maildir layout; ok false
// drops it.
func cpMailPath(rel string) (string, bool) {
	rest, ok := strings.CutPrefix(rel, "mail/")
	if !ok {
		return rel, true
	}
	if rel == "mail" || rest == "" {
		return "mail", true
	}
	parts := strings.SplitN(rest, "/", 3)
	dom := parts[0]
	if !strings.Contains(dom, ".") || strings.HasPrefix(dom, ".") {
		return "", false // the account's own mailbox and cPanel's files
	}
	if len(parts) == 1 {
		return "mail/" + dom, true
	}
	box := parts[1]
	if box == "" || strings.HasPrefix(box, ".") {
		return "", false
	}
	if len(parts) == 2 {
		return "mail/" + dom + "/" + box, true
	}
	inner := parts[2]
	if base := path.Base(inner); strings.HasPrefix(base, "dovecot.index") || strings.HasPrefix(base, "dovecot.list.index") || base == "maildirsize" {
		return "", false
	}
	return "mail/" + dom + "/" + box + "/Maildir/" + inner, true
}

// tarSource is a tar being read.
type tarSource interface {
	Next() (*tar.Header, error)
	Read([]byte) (int, error)
}

// writeHomeTar writes the account's home from a cPanel backup as a clean
// tar for tar running as the account.
func writeHomeTar(src tarSource, prefix string, w io.Writer) error {
	tw := tar.NewWriter(w)
	for {
		hdr, err := src.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if prefix != "" {
			rest, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			name = rest
		}
		name = strings.TrimPrefix(name, "./")
		if name == "" || name == "." || cpSkipHome(name) {
			continue
		}
		var keep bool
		if name, keep = cpMailPath(name); !keep {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
		default:
			continue // no devices, hard links or fifos
		}
		out := &tar.Header{Name: name, Typeflag: hdr.Typeflag, Mode: hdr.Mode & 0o777, Size: hdr.Size, ModTime: hdr.ModTime, Linkname: hdr.Linkname, Format: tar.FormatPAX}
		switch hdr.Typeflag {
		case tar.TypeDir:
			out.Mode |= 0o700
		case tar.TypeReg:
			out.Mode |= 0o600
		}
		if err := tw.WriteHeader(out); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, src); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

// RestoreImportHome unpacks the home of a backup of either panel into the
// account's home, as the account; mail goes into XCP's Maildirs.
func (a *Accounts) RestoreImportHome(ctx context.Context, name, source, username string) error {
	if err := ourUser(username); err != nil {
		return err
	}
	var err error
	switch source {
	case SourceDirectAdmin:
		err = a.restoreDAHome(ctx, name, username)
	case SourceHestia:
		err = a.restoreHestiaHome(ctx, name, username)
	case SourceCyberPanel:
		err = a.restoreCyberHome(ctx, name, username)
	default:
		err = a.RestoreCPanelHome(ctx, name, username)
	}
	if err == nil {
		removePlaceholders(filepath.Join(a.HomesRoot, username))
	}
	return err
}

// RestoreImportDatabase loads a dump of a backup of either panel into a
// database of the account, as a temporary user limited to it.
func (a *Accounts) RestoreImportDatabase(ctx context.Context, my *MySQL, run *execx.Runner, name, source, username, from, to string) error {
	if source != SourceDirectAdmin && source != SourceHestia && source != SourceCyberPanel {
		return a.RestoreCPanelDatabase(ctx, my, run, name, username, from, to)
	}
	if err := CheckMySQLName(username, to, MaxDatabaseName); err != nil {
		return err
	}
	if my == nil {
		return fmt.Errorf("%w: MariaDB", ErrNotInstalled)
	}
	if !pgNameRe.MatchString(strings.ToLower(from)) || len(from) > MaxDatabaseName {
		return invalid("%q is not a database name", from)
	}
	switch source {
	case SourceHestia:
		return a.restoreHestiaDatabase(ctx, my, run, name, username, from, to)
	case SourceCyberPanel:
		return a.restoreCyberDatabase(ctx, my, run, name, username, from, to)
	}
	return a.restoreDADatabase(ctx, my, run, name, username, from, to)
}

// RestoreCPanelHome unpacks the home of a cPanel backup into the account's
// home, as the account; mail goes into XCP's Maildirs.
func (a *Accounts) RestoreCPanelHome(ctx context.Context, name, username string) error {
	if err := ourUser(username); err != nil {
		return err
	}
	tr, closeArchive, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer closeArchive()
	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(func() error {
			for {
				hdr, err := tr.Next()
				if errors.Is(err, io.EOF) {
					return writeHomeTar(&prefixed{used: true, tr: tr}, "-", pw) // no home: an empty tar
				}
				if err != nil {
					return err
				}
				top, rel := cpRel(hdr.Name)
				switch {
				case rel == "homedir.tar" && hdr.Typeflag == tar.TypeReg:
					return writeHomeTar(tar.NewReader(tr), "", pw)
				case strings.HasPrefix(rel, "homedir/"):
					// homedir/ entries: this one and the rest.
					return writeHomeTar(&prefixed{first: hdr, tr: tr}, top+"/homedir/", pw)
				}
			}
		}())
	}()
	res, err := a.runAsUserStdin(ctx, username, "", []string{
		TarPath, "--extract", "--file=-", "--no-same-owner", "--no-overwrite-dir", "--delay-directory-restore",
	}, pr, backupMaxRuntime)
	pr.Close()
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("unpack the home: %s", strings.TrimSpace(res.Output))
	}
	removePlaceholders(filepath.Join(a.HomesRoot, username))
	return nil
}

// prefixed replays a header already read before the rest of a tar.
type prefixed struct {
	first *tar.Header
	tr    *tar.Reader
	used  bool
}

func (p *prefixed) Next() (*tar.Header, error) {
	if !p.used {
		p.used = true
		return p.first, nil
	}
	return p.tr.Next()
}

func (p *prefixed) Read(b []byte) (int, error) { return p.tr.Read(b) }

// dumpFilter drops the lines that would name a database of their own.
func dumpFilter(dst io.Writer, src io.Reader) error {
	br := bufio.NewReaderSize(src, 1<<20)
	midLine := false
	for {
		line, err := br.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) && !errors.Is(err, io.EOF) {
			return err
		}
		head := bytes.ToUpper(line[:min(len(line), 20)])
		if midLine || !bytes.HasPrefix(head, []byte("USE `")) && !bytes.HasPrefix(head, []byte("CREATE DATABASE")) {
			if _, werr := dst.Write(line); werr != nil {
				return werr
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			midLine = true
		case errors.Is(err, io.EOF):
			return nil
		default:
			midLine = false
		}
	}
}

// RestoreCPanelDatabase loads a dump of a cPanel backup into a database of
// the account, as a temporary user limited to it.
func (a *Accounts) RestoreCPanelDatabase(ctx context.Context, my *MySQL, run *execx.Runner, name, username, from, to string) error {
	if err := CheckMySQLName(username, to, MaxDatabaseName); err != nil {
		return err
	}
	if my == nil {
		return fmt.Errorf("%w: MariaDB", ErrNotInstalled)
	}
	if !pgNameRe.MatchString(strings.ToLower(from)) || len(from) > MaxDatabaseName {
		return invalid("%q is not a database name", from)
	}
	tr, closeArchive, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer closeArchive()
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return invalid("the backup has no dump of %s", from)
		}
		if err != nil {
			return fmt.Errorf("find the dump of %s: %w", from, err)
		}
		if _, rel := cpRel(hdr.Name); rel != "mysql/"+from+".sql" || hdr.Typeflag != tar.TypeReg {
			continue
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(dumpFilter(pw, tr)) }()
		err = my.runDump(ctx, run, username, to, pr, true)
		pr.Close()
		return err
	}
}
