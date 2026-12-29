package agent

import (
	"archive/tar"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"github.com/klauspost/compress/gzip"

	"github.com/siyamex/XCP/internal/execx"
)

// Importing CyberPanel backups (ADM-MIG-03, ADR-0200): backup-<domain>-
// <date>.tar.gz, a tar of ./ with meta.xml (the site, its child domains,
// databases with their users' hashes, aliases, mailboxes with theirs),
// public_html/ (the whole of /home/<domain>/), vmail/<box>/Maildir (the
// main domain's mail) and <db>.sql or .sql.gz. Older ones hold
// public_html.tar.gz (the document root) instead.

// SourceCyberPanel is the import source of CyberPanel backups.
const SourceCyberPanel = "cyberpanel"

// cyberMeta is the part of meta.xml the import uses.
type cyberMeta struct {
	MasterDomain string `xml:"masterDomain"`
	ExternalApp  string `xml:"externalApp"` // the site's system user
	Email        string `xml:"email"`
	Children     []struct {
		Domain string `xml:"domain"`
		Path   string `xml:"path"`
	} `xml:"ChildDomains>domain"`
	Databases []struct {
		Name     string `xml:"dbName"`
		User     string `xml:"dbUser"`   // older backups: one user, beside the name
		Password string `xml:"password"` // with it
		Users    []struct {
			User     string `xml:"dbUser"`
			Host     string `xml:"dbHost"`
			Password string `xml:"password"`
		} `xml:"databaseUsers"`
	} `xml:"Databases>database"`
	Aliases []string `xml:"Aliases>alias"`
	Emails  []struct {
		Email    string `xml:"email"`
		Password string `xml:"password"`
	} `xml:"emails>emailAccount"`
	DNS []struct {
		Type string `xml:"type"`
	} `xml:"dnsrecords>dnsrecord"`
}

// cyberFirst tells whether a backup's first real entry is CyberPanel's: a
// file at the top, or its public_html or vmail folder.
func cyberFirst(rel string, dir bool) bool {
	top, _, nested := strings.Cut(rel, "/")
	return top == "public_html" || top == "vmail" || !nested && !dir
}

// InspectCyberPanel reads a CyberPanel backup of the import folder.
func (a *Accounts) InspectCyberPanel(_ context.Context, name string) (CPManifest, error) {
	tr, done, err := a.openImport(name)
	if err != nil {
		return CPManifest{}, err
	}
	defer done()
	m := CPManifest{Source: SourceCyberPanel}
	var meta *cyberMeta
	dumps := map[string]bool{}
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
		rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		switch {
		case rel == "meta.xml":
			b, err := readSmall(tr)
			if err != nil {
				return m, invalid("meta.xml could not be read: %v", err)
			}
			meta = &cyberMeta{}
			if err := xml.Unmarshal(b, meta); err != nil {
				return m, invalid("meta.xml is not valid: %v", err)
			}
		case strings.HasPrefix(rel, "public_html/") || strings.HasPrefix(rel, "vmail/") || rel == "public_html.tar.gz":
			m.HomeBytes += hdr.Size
		case !strings.Contains(rel, "/") && (strings.HasSuffix(rel, ".sql") || strings.HasSuffix(rel, ".sql.gz")):
			dumps[strings.TrimSuffix(strings.TrimSuffix(rel, ".gz"), ".sql")] = true
		}
	}
	if meta == nil || meta.MasterDomain == "" || meta.ExternalApp == "" {
		return m, invalid("this is not a CyberPanel backup: no meta.xml with the domain and its user")
	}
	m.User, m.MainDomain, m.Email = meta.ExternalApp, strings.ToLower(meta.MasterDomain), meta.Email
	home := "/home/" + meta.MasterDomain + "/"
	for _, c := range meta.Children {
		d := strings.ToLower(strings.TrimSpace(c.Domain))
		if d == "" {
			continue
		}
		root, ok := strings.CutPrefix(path.Clean(c.Path)+"/", home)
		root = strings.TrimSuffix(root, "/")
		if !ok || root == "" {
			m.warn("%s was served from %s, outside the site's folder: here it is public_html/%s", d, c.Path, d)
			root = "public_html/" + d
		}
		if strings.HasSuffix(d, "."+m.MainDomain) {
			m.Domains = append(m.Domains, CPDomain{Name: d, Kind: "sub", Parent: m.MainDomain, DocRoot: root})
		} else {
			m.Domains = append(m.Domains, CPDomain{Name: d, Kind: "addon", DocRoot: root})
		}
	}
	for _, al := range meta.Aliases {
		if al = strings.ToLower(strings.TrimSpace(al)); al != "" && al != "www."+m.MainDomain {
			m.Domains = append(m.Domains, CPDomain{Name: al, Kind: "alias", Parent: m.MainDomain})
		}
	}
	for _, db := range meta.Databases {
		if db.Name == "" {
			continue
		}
		if !dumps[db.Name] {
			m.warn("database %s has no dump in the backup: not imported", db.Name)
			continue
		}
		m.Databases = append(m.Databases, db.Name)
		users := db.Users
		if len(users) == 0 && db.User != "" {
			users = append(users, struct {
				User     string `xml:"dbUser"`
				Host     string `xml:"dbHost"`
				Password string `xml:"password"`
			}{User: db.User, Password: db.Password})
		}
		for _, u := range users {
			if u.User == "" || u.Host != "" && u.Host != "localhost" {
				continue
			}
			idx := slices.IndexFunc(m.DBUsers, func(x CPDBUser) bool { return x.Name == u.User })
			if idx < 0 {
				h := strings.ToUpper(u.Password)
				if !nativeHashRe.MatchString(h) {
					m.warn("database user %s has no password in the backup: it gets a new one", u.User)
					h = ""
				}
				m.DBUsers = append(m.DBUsers, CPDBUser{Name: u.User, Hash: h})
				idx = len(m.DBUsers) - 1
			}
			m.DBUsers[idx].Grants = append(m.DBUsers[idx].Grants, CPGrant{Database: db.Name, Privileges: []string{PrivilegeAll}})
		}
	}
	if slices.ContainsFunc(m.Databases, func(db string) bool { return !strings.HasPrefix(db, m.User+"_") }) {
		m.warn("CyberPanel names databases after the domain: here they and their users start with %s_, so change the names in the site's settings (wp-config.php and the like) after the import", m.User)
	}
	shadow := map[string]map[string]string{}
	for _, e := range meta.Emails {
		local, dom, ok := strings.Cut(strings.ToLower(e.Email), "@")
		if !ok || local == "" {
			continue
		}
		h := e.Password
		if i := strings.Index(h, "}"); strings.HasPrefix(h, "{") && i > 0 {
			h = h[i+1:] // {CRYPT}$2y$...
		}
		if shadow[dom] == nil {
			shadow[dom] = map[string]string{}
		}
		shadow[dom][local] = h
		if dom != m.MainDomain {
			m.warn("the mail of %s is not in the backup (CyberPanel keeps the main domain's only)", e.Email)
		}
	}
	m.mailboxes(shadow, nil)
	if len(meta.DNS) > 0 {
		m.warn("DNS zones are made from this server's template: the %d records of the backup are not imported", len(meta.DNS))
	}
	slices.SortFunc(m.DBUsers, func(a, b CPDBUser) int { return strings.Compare(a.Name, b.Name) })
	return m, nil
}

// cyberHomeName maps an entry of a CyberPanel backup to the home of the
// account whose main domain is domain; ok false drops it.
func cyberHomeName(rel, domain string) (string, bool) {
	if rest, ok := strings.CutPrefix(rel, "public_html/"); ok {
		first, _, _ := strings.Cut(rest, "/")
		switch first {
		case "", "logs", "backup", "incbackup", "incrementalbackups", "mail", ".trash", "tmp":
			return "", false
		}
		return rest, true
	}
	if rest, ok := strings.CutPrefix(rel, "vmail/"); ok {
		box, inner, _ := strings.Cut(rest, "/")
		inner, ok := strings.CutPrefix(inner, "Maildir/")
		if !ok || box == "" || inner == "" {
			return "", false
		}
		return cpMailPath("mail/" + domain + "/" + box + "/" + inner)
	}
	return "", false
}

// writeCyberHomeTar writes the home of a CyberPanel backup as a clean tar.
func writeCyberHomeTar(tr *tar.Reader, domain string, w io.Writer) error {
	tw := tar.NewWriter(w)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if rel == "public_html.tar.gz" && hdr.Typeflag == tar.TypeReg {
			zr, err := gzip.NewReader(tr)
			if err != nil {
				return fmt.Errorf("public_html.tar.gz: %w", err)
			}
			inner := tar.NewReader(zr)
			for {
				ih, err := inner.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return fmt.Errorf("public_html.tar.gz: %w", err)
				}
				name := strings.TrimPrefix(strings.TrimPrefix(path.Clean("/"+ih.Name), "/"), "./")
				if name != "" && name != "." {
					if err := copyEntry(tw, ih, "public_html/"+name, inner); err != nil {
						return err
					}
				}
			}
			continue
		}
		if name, ok := cyberHomeName(rel, domain); ok {
			if err := copyEntry(tw, hdr, name, tr); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

// restoreCyberHome unpacks a CyberPanel backup's home as the account.
func (a *Accounts) restoreCyberHome(ctx context.Context, name, username string) error {
	m, err := a.InspectCyberPanel(ctx, name)
	if err != nil {
		return err
	}
	tr, done, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer done()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeCyberHomeTar(tr, m.MainDomain, pw)) }()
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
	return nil
}

// restoreCyberDatabase loads <from>.sql (or .sql.gz) of the backup into a database.
func (a *Accounts) restoreCyberDatabase(ctx context.Context, my *MySQL, run *execx.Runner, name, username, from, to string) error {
	tr, done, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer done()
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return invalid("the backup has no dump of %s", from)
		}
		if err != nil {
			return fmt.Errorf("find the dump of %s: %w", from, err)
		}
		rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if hdr.Typeflag != tar.TypeReg || rel != from+".sql" && rel != from+".sql.gz" {
			continue
		}
		var src io.Reader = tr
		if strings.HasSuffix(rel, ".gz") {
			zr, err := gzip.NewReader(tr)
			if err != nil {
				return err
			}
			defer zr.Close()
			src = zr
		}
		pr, pw := io.Pipe()
		go func() { pw.CloseWithError(dumpFilter(pw, src)) }()
		err = my.runDump(ctx, run, username, to, pr, true)
		pr.Close()
		return err
	}
}
