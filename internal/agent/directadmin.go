package agent

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/klauspost/compress/gzip"

	"github.com/siyamex/XCP/internal/execx"
)

// Importing DirectAdmin backups (ADM-MIG-02, ADR-0062): user.<reseller>.
// <user>.tar.gz (or .tar.zst), with backup/ (settings, mail, dumps) and
// domains/ (the sites) at its root, and the rest of the home in
// backup/home.tar.gz.

// Import sources.
const (
	SourceCPanel      = "cpanel"
	SourceDirectAdmin = "directadmin"
)

// daPrivs maps DirectAdmin's privilege columns to MariaDB's names.
var daPrivs = map[string]string{
	"select_priv": "SELECT", "insert_priv": "INSERT", "update_priv": "UPDATE", "delete_priv": "DELETE",
	"create_priv": "CREATE", "drop_priv": "DROP", "index_priv": "INDEX", "alter_priv": "ALTER",
	"create_tmp_table_priv": "CREATE TEMPORARY TABLES", "lock_tables_priv": "LOCK TABLES", "execute_priv": "EXECUTE",
	"create_view_priv": "CREATE VIEW", "show_view_priv": "SHOW VIEW", "create_routine_priv": "CREATE ROUTINE",
	"alter_routine_priv": "ALTER ROUTINE", "event_priv": "EVENT", "trigger_priv": "TRIGGER", "references_priv": "REFERENCES",
}

func kvLines(b []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.SplitSeq(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

// importSource tells which panel made a backup by its first entry:
// DirectAdmin's, Hestia's and CyberPanel's have no top folder of their own.
func (a *Accounts) importSource(name string) (string, error) {
	tr, done, err := a.openImport(name)
	if err != nil {
		return "", err
	}
	defer done()
	var hdr *tar.Header
	for {
		if hdr, err = tr.Next(); err != nil {
			return "", invalid("the backup is empty or damaged: %v", err)
		}
		if rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/"); rel != "" { // Hestia's tars start with "./"
			if top, _, _ := strings.Cut(rel, "/"); slices.Contains(hestiaTops, top) {
				return SourceHestia, nil
			}
			if cyberFirst(rel, hdr.Typeflag == tar.TypeDir) {
				return SourceCyberPanel, nil
			}
			break
		}
	}
	first, _ := cpRel(hdr.Name)
	if first == "backup" || first == "domains" {
		return SourceDirectAdmin, nil
	}
	return SourceCPanel, nil
}

// InspectImport reads a backup of either panel.
func (a *Accounts) InspectImport(ctx context.Context, name string) (CPManifest, error) {
	src, err := a.importSource(name)
	if err != nil {
		return CPManifest{}, err
	}
	switch src {
	case SourceDirectAdmin:
		return a.InspectDirectAdmin(ctx, name)
	case SourceHestia:
		return a.InspectHestia(ctx, name)
	case SourceCyberPanel:
		return a.InspectCyberPanel(ctx, name)
	}
	m, err := a.InspectCPanel(ctx, name)
	m.Source = SourceCPanel
	return m, err
}

// InspectDirectAdmin reads a DirectAdmin backup of the import folder.
func (a *Accounts) InspectDirectAdmin(_ context.Context, name string) (CPManifest, error) {
	tr, done, err := a.openImport(name)
	if err != nil {
		return CPManifest{}, err
	}
	defer done()
	m := CPManifest{Source: SourceDirectAdmin}
	var domains []string
	subs := map[string][]string{}
	pointers := map[string][]string{}
	shadow := map[string]map[string]string{}
	quotas := map[string]map[string]int64{}
	dbConfs := map[string][]byte{}
	small := func(r io.Reader, what string) []byte {
		b, err := readSmall(r)
		if err != nil {
			m.warn("%s could not be read: %v", what, err)
		}
		return b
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
		rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		parts := strings.Split(rel, "/")
		switch {
		case rel == "backup/user.conf":
			kv := kvLines(small(tr, rel))
			m.User, m.MainDomain, m.Email, m.Plan = kv["username"], strings.ToLower(kv["domain"]), kv["email"], kv["package"]
		case len(parts) == 3 && parts[0] == "backup" && parts[2] == "domain.conf":
			domains = append(domains, strings.ToLower(parts[1]))
		case len(parts) == 3 && parts[0] == "backup" && parts[2] == "subdomain.list":
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				if s := strings.ToLower(strings.TrimSpace(line)); s != "" {
					subs[parts[1]] = append(subs[parts[1]], s)
				}
			}
		case len(parts) == 3 && parts[0] == "backup" && parts[2] == "domain.pointers":
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				ptr, rest, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok || ptr == "" {
					continue
				}
				if !strings.Contains(rest, "alias") {
					m.warn("pointer %s redirected to %s: here it shows the site", ptr, parts[1])
				}
				pointers[parts[1]] = append(pointers[parts[1]], strings.ToLower(ptr))
			}
		case len(parts) == 4 && parts[0] == "backup" && parts[2] == "email" && parts[3] == "passwd":
			dom := strings.ToLower(parts[1])
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				f := strings.Split(strings.TrimSpace(line), ":")
				if len(f) >= 2 && f[0] != "" {
					if shadow[dom] == nil {
						shadow[dom] = map[string]string{}
					}
					shadow[dom][f[0]] = f[1]
				}
			}
		case len(parts) == 4 && parts[0] == "backup" && parts[2] == "email" && parts[3] == "quota":
			dom := strings.ToLower(parts[1])
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				local, v, ok := strings.Cut(strings.TrimSpace(line), ":")
				if q, err := strconv.ParseInt(v, 10, 64); ok && err == nil {
					if quotas[dom] == nil {
						quotas[dom] = map[string]int64{}
					}
					quotas[dom][local] = q / (1 << 20)
				}
			}
		case len(parts) == 4 && parts[0] == "backup" && parts[2] == "email" && parts[3] == "aliases":
			dom := strings.ToLower(parts[1])
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				local, dest, ok := strings.Cut(strings.TrimSpace(line), ":")
				if !ok || local == "" {
					continue
				}
				var to []string
				for t := range strings.SplitSeq(dest, ",") {
					t = strings.TrimSpace(t)
					if strings.Count(t, "@") == 1 && !strings.ContainsAny(t, " |:\"") {
						to = append(to, t)
					} else if t != "" {
						m.warn("forwarder %s@%s to %q is not imported", local, dom, t)
					}
				}
				if len(to) > 0 {
					m.Forwarders = append(m.Forwarders, CPForwarder{Domain: dom, Local: local, To: to})
				}
			}
		case len(parts) == 4 && parts[0] == "backup" && parts[2] == "email" && (parts[3] == "autoresponder.conf" || parts[3] == "vacation.conf") && hdr.Size > 0:
			m.warn("the autoresponders of %s are not imported", parts[1])
		case len(parts) == 2 && parts[0] == "backup" && parts[1] == "crontab.conf":
			for line := range strings.SplitSeq(string(small(tr, rel)), "\n") {
				k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
				if !ok {
					continue
				}
				if _, err := strconv.Atoi(k); err != nil {
					m.warn("cron setting %s=%s is not imported", k, v)
					continue
				}
				if cronFieldsRe.MatchString(strings.TrimSpace(v)) {
					m.Cron = append(m.Cron, strings.TrimSpace(v))
				}
			}
		case len(parts) == 2 && parts[0] == "backup" && strings.HasSuffix(parts[1], ".conf") && parts[1] != "user.conf" && parts[1] != "crontab.conf" && parts[1] != "ticket.conf":
			dbConfs[strings.TrimSuffix(parts[1], ".conf")] = small(tr, rel)
		case len(parts) == 2 && parts[0] == "backup" && (strings.HasSuffix(parts[1], ".sql") || strings.HasSuffix(parts[1], ".sql.gz")):
			db := strings.TrimSuffix(strings.TrimSuffix(parts[1], ".gz"), ".sql")
			m.Databases = append(m.Databases, db)
		case len(parts) == 2 && rel == "backup/home.tar.gz":
			m.HomeBytes += hdr.Size
		case parts[0] == "domains":
			m.HomeBytes += hdr.Size
		case len(parts) >= 3 && parts[0] == "backup" && parts[2] == "domain.cert":
			m.warn("SSL certificate of %s is not imported: AutoSSL issues new ones", parts[1])
		}
	}
	if m.User == "" || m.MainDomain == "" {
		return m, invalid("this is not a DirectAdmin backup: no backup/user.conf with the user and domain")
	}
	slices.Sort(domains)
	for _, d := range domains {
		if d != m.MainDomain {
			m.Domains = append(m.Domains, CPDomain{Name: d, Kind: "addon", DocRoot: "domains/" + d + "/public_html"})
		}
	}
	for _, d := range append([]string{m.MainDomain}, domains...) {
		for _, s := range subs[d] {
			m.Domains = append(m.Domains, CPDomain{Name: s + "." + d, Kind: "sub", Parent: d, DocRoot: "domains/" + d + "/public_html/" + s})
		}
		subs[d] = nil
		for _, p := range pointers[d] {
			m.Domains = append(m.Domains, CPDomain{Name: p, Kind: "alias", Parent: d})
		}
		pointers[d] = nil
	}
	m.MainDocRoot = "domains/" + m.MainDomain + "/public_html"
	// The account's own mailbox is the Linux user, not a mailbox.
	m.mailboxes(shadow, quotas)
	for _, db := range m.Databases {
		m.daDBUsers(db, dbConfs[db])
	}
	slices.SortFunc(m.DBUsers, func(a, b CPDBUser) int { return strings.Compare(a.Name, b.Name) })
	return m, nil
}

// daDBUsers reads a database's .conf: one line per user with its hash and
// privileges, as a query string.
func (m *CPManifest) daDBUsers(db string, conf []byte) {
	for line := range strings.SplitSeq(string(conf), "\n") {
		user, rest, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || !strings.Contains(rest, "passwd=") || user == m.User {
			continue
		}
		q, err := url.ParseQuery(rest)
		if err != nil {
			m.warn("database user %s of %s could not be read", user, db)
			continue
		}
		var privs []string
		for col, name := range daPrivs {
			if q.Get(col) == "Y" {
				privs = append(privs, name)
			}
		}
		if len(privs) >= len(daPrivs)-2 {
			privs = []string{PrivilegeAll}
		}
		slices.Sort(privs)
		idx := slices.IndexFunc(m.DBUsers, func(u CPDBUser) bool { return u.Name == user })
		if idx < 0 {
			h := strings.ToUpper(q.Get("passwd"))
			if !nativeHashRe.MatchString(h) {
				m.warn("database user %s has no password in the backup: it gets a new one", user)
				h = ""
			}
			m.DBUsers = append(m.DBUsers, CPDBUser{Name: user, Hash: h})
			idx = len(m.DBUsers) - 1
		}
		if len(privs) > 0 {
			m.DBUsers[idx].Grants = append(m.DBUsers[idx].Grants, CPGrant{Database: db, Privileges: privs})
		}
	}
}

// daHomeName maps an entry of a DirectAdmin backup to the home; ok false
// drops it.
func daHomeName(rel string) (string, bool) {
	parts := strings.Split(rel, "/")
	switch {
	case parts[0] == "domains":
		if len(parts) >= 3 && (parts[2] == "logs" || parts[2] == "stats") {
			return "", false
		}
		return rel, true
	case len(parts) >= 6 && parts[0] == "backup" && parts[2] == "email" && parts[3] == "data" && parts[4] == "imap":
		// backup/<domain>/email/data/imap/<box>/Maildir/...
		base := path.Base(rel)
		if strings.HasPrefix(base, "dovecot.index") || strings.HasPrefix(base, "dovecot.list.index") || base == "maildirsize" {
			return "", false
		}
		return path.Join("mail", parts[1], path.Join(parts[5:]...)), true
	}
	return "", false
}

// daHomeRest maps an entry of backup/home.tar.gz; what DirectAdmin keeps
// elsewhere in the backup stays out.
func daHomeRest(rel string) (string, bool) {
	first, _, _ := strings.Cut(rel, "/")
	switch first {
	case "", ".", "domains", "imap", "backup", ".trash", "tmp", ".php", "Maildir":
		return "", false
	}
	return rel, true
}

func copyEntry(tw *tar.Writer, hdr *tar.Header, name string, r io.Reader) error {
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
	default:
		return nil
	}
	out := &tar.Header{Name: name, Typeflag: hdr.Typeflag, Mode: hdr.Mode & 0o777, Size: hdr.Size, ModTime: hdr.ModTime, Linkname: hdr.Linkname, Format: tar.FormatPAX}
	switch hdr.Typeflag {
	case tar.TypeDir:
		out.Mode |= 0o700
		out.Size = 0
	case tar.TypeReg:
		out.Mode |= 0o600
	default:
		out.Size = 0
	}
	if err := tw.WriteHeader(out); err != nil {
		return err
	}
	if hdr.Typeflag == tar.TypeReg {
		_, err := io.Copy(tw, r)
		return err
	}
	return nil
}

// writeDAHomeTar writes the home of a DirectAdmin backup as a clean tar.
func writeDAHomeTar(tr *tar.Reader, w io.Writer) error {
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
		if rel == "backup/home.tar.gz" && hdr.Typeflag == tar.TypeReg {
			zr, err := gzip.NewReader(tr)
			if err != nil {
				return fmt.Errorf("home.tar.gz: %w", err)
			}
			inner := tar.NewReader(zr)
			for {
				ih, err := inner.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return fmt.Errorf("home.tar.gz: %w", err)
				}
				name := strings.TrimPrefix(strings.TrimPrefix(path.Clean("/"+ih.Name), "/"), "./")
				if name, ok := daHomeRest(name); ok {
					if err := copyEntry(tw, ih, name, inner); err != nil {
						return err
					}
				}
			}
			continue
		}
		if name, ok := daHomeName(rel); ok {
			if err := copyEntry(tw, hdr, name, tr); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

// restoreDAHome unpacks a DirectAdmin backup's home as the account.
func (a *Accounts) restoreDAHome(ctx context.Context, name, username string) error {
	tr, done, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer done()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeDAHomeTar(tr, pw)) }()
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

// restoreDADatabase loads backup/<from>.sql (or .sql.gz) into a database.
func (a *Accounts) restoreDADatabase(ctx context.Context, my *MySQL, run *execx.Runner, name, username, from, to string) error {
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
		if hdr.Typeflag != tar.TypeReg || (rel != "backup/"+from+".sql" && rel != "backup/"+from+".sql.gz") {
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
