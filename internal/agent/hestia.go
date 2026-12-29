package agent

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"

	"github.com/siyamex/XCP/internal/execx"
)

// Importing HestiaCP (and VestaCP) backups (ADM-MIG-03, ADR-0199):
// <user>.<date>.tar, uncompressed, with pam/passwd, hestia/ (vesta/) the
// panel's records, web/<domain>/domain_data.tar.zst (or .tar.gz),
// mail/<domain>/ the accounts' records and accounts.tar.zst (their
// Maildirs), db/<db>/ the record and <db>.mysql.sql.zst, cron/cron.conf and
// user_dir/<item>.tar.zst for the rest of the home. Sites keep Hestia's
// folders (web/<domain>/public_html), so paths in their settings still work.

// SourceHestia is the import source of HestiaCP and VestaCP backups.
const SourceHestia = "hestia"

// hestiaTops are the top entries of a Hestia backup (.zstd: its mark of zstd archives).
var hestiaTops = []string{"pam", "hestia", "vesta", "web", "mail", "db", "dns", "cron", "user_dir", ".zstd"}

// hestiaKV reads one record: KEY='value' KEY2='value'.
func hestiaKV(line string) map[string]string {
	out := map[string]string{}
	for {
		line = strings.TrimLeft(line, " \t")
		k, rest, ok := strings.Cut(line, "='")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			return out
		}
		v, after, ok := strings.Cut(rest, "'")
		if !ok {
			return out
		}
		out[k] = v
		line = after
	}
}

func hestiaRecords(b []byte) []map[string]string {
	var out []map[string]string
	for line := range strings.SplitSeq(string(b), "\n") {
		if kv := hestiaKV(line); len(kv) > 0 {
			out = append(out, kv)
		}
	}
	return out
}

func hestiaList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// hestiaArchive tells whether a name is one of the backup's inner archives.
func hestiaArchive(name, base string) bool {
	return name == base+".tar.zst" || name == base+".tar.gz"
}

// hestiaHomeArchive tells whether an entry is an archive of the home: a
// site's files, a domain's mailboxes or an item of user_dir.
func hestiaHomeArchive(parts []string) bool {
	last := parts[len(parts)-1]
	switch {
	case len(parts) == 3 && parts[0] == "web":
		return hestiaArchive(last, "domain_data")
	case len(parts) == 3 && parts[0] == "mail":
		return hestiaArchive(last, "accounts")
	case len(parts) == 2 && parts[0] == "user_dir":
		return strings.HasSuffix(last, ".tar.zst") || strings.HasSuffix(last, ".tar.gz")
	}
	return false
}

// innerTar opens an archive inside the backup, zstd or gzip by its name.
func innerTar(r io.Reader, name string) (*tar.Reader, func(), error) {
	if strings.HasSuffix(name, ".zst") {
		zr, err := zstd.NewReader(bufio.NewReaderSize(r, 1<<20), zstd.WithDecoderMaxMemory(256<<20))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		return tar.NewReader(zr), zr.Close, nil
	}
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	return tar.NewReader(zr), func() { zr.Close() }, nil
}

// InspectHestia reads a HestiaCP backup of the import folder.
func (a *Accounts) InspectHestia(_ context.Context, name string) (CPManifest, error) {
	tr, done, err := a.openImport(name)
	if err != nil {
		return CPManifest{}, err
	}
	defer done()
	m := CPManifest{Source: SourceHestia}
	type web struct{ aliases []string }
	webs := map[string]web{}
	shadow := map[string]map[string]string{}
	quotas := map[string]map[string]int64{}
	var mailDomains []string
	small := func(r io.Reader, what string) []byte {
		b, err := readSmall(r)
		if err != nil {
			m.warn("%s could not be read: %v", what, err)
		}
		return b
	}
	dnsWarned := false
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
		conf := len(parts) == 4 && (parts[2] == "hestia" || parts[2] == "vesta")
		switch {
		case rel == "pam/passwd":
			m.User, _, _ = strings.Cut(string(small(tr, rel)), ":")
		case rel == "hestia/user.conf" || rel == "vesta/user.conf":
			if rs := hestiaRecords(small(tr, rel)); len(rs) > 0 {
				m.Email, m.Plan = rs[0]["CONTACT"], rs[0]["PACKAGE"]
			}
		case conf && parts[0] == "web" && parts[3] == "web.conf":
			for _, r := range hestiaRecords(small(tr, rel)) {
				if d := strings.ToLower(r["DOMAIN"]); d != "" {
					webs[d] = web{aliases: hestiaList(r["ALIAS"])}
					if r["CUSTOM_DOCROOT"] != "" {
						m.warn("%s had its own document root (%s): here it is web/%s/public_html", d, r["CUSTOM_DOCROOT"], d)
					}
				}
			}
		case (len(parts) == 3 && (parts[0] == "web" || parts[0] == "mail") || len(parts) == 2 && parts[0] == "user_dir") && (strings.HasSuffix(rel, ".tar.zst") || strings.HasSuffix(rel, ".tar.gz")):
			m.HomeBytes += hdr.Size
		case conf && parts[0] == "mail" && parts[3] == parts[1]+".conf":
			dom := strings.ToLower(parts[1])
			mailDomains = append(mailDomains, dom)
			for _, r := range hestiaRecords(small(tr, rel)) {
				local := strings.ToLower(r["ACCOUNT"])
				if local == "" {
					continue
				}
				h := r["MD5"]
				if i := strings.Index(h, "}"); strings.HasPrefix(h, "{") && i > 0 {
					h = h[i+1:] // {SHA512-CRYPT}$6$...
				}
				if shadow[dom] == nil {
					shadow[dom], quotas[dom] = map[string]string{}, map[string]int64{}
				}
				shadow[dom][local] = h
				if q, err := strconv.ParseInt(r["QUOTA"], 10, 64); err == nil {
					quotas[dom][local] = q
				}
				for _, al := range hestiaList(r["ALIAS"]) {
					m.Forwarders = append(m.Forwarders, CPForwarder{Domain: dom, Local: al, To: []string{local + "@" + dom}})
				}
				if fwd := hestiaList(r["FWD"]); len(fwd) > 0 {
					m.Forwarders = append(m.Forwarders, CPForwarder{Domain: dom, Local: local, To: fwd})
					if r["FWD_ONLY"] == "yes" {
						m.warn("%s@%s was forwarded without a copy in Hestia: check its forwarder after the import", local, dom)
					}
				}
				if r["AUTOREPLY"] == "yes" {
					m.warn("the autoresponder of %s@%s is not imported", local, dom)
				}
			}
		case conf && parts[0] == "mail" && parts[3] == "mail.conf":
			for _, r := range hestiaRecords(small(tr, rel)) {
				if c := r["CATCHALL"]; c != "" {
					m.warn("the catch-all address of %s (%s) is not imported", parts[1], c)
				}
			}
		case conf && parts[0] == "db" && parts[3] == "db.conf":
			for _, r := range hestiaRecords(small(tr, rel)) {
				db := r["DB"]
				if db == "" {
					continue
				}
				if t := r["TYPE"]; t != "" && t != "mysql" {
					m.warn("database %s is %s: only MySQL databases are imported", db, t)
					continue
				}
				m.Databases = append(m.Databases, db)
				user := r["DBUSER"]
				if user == "" || user == m.User {
					continue
				}
				idx := slices.IndexFunc(m.DBUsers, func(u CPDBUser) bool { return u.Name == user })
				if idx < 0 {
					h := strings.ToUpper(r["MD5"])
					if !nativeHashRe.MatchString(h) {
						m.warn("database user %s has no password in the backup: it gets a new one", user)
						h = ""
					}
					m.DBUsers = append(m.DBUsers, CPDBUser{Name: user, Hash: h})
					idx = len(m.DBUsers) - 1
				}
				m.DBUsers[idx].Grants = append(m.DBUsers[idx].Grants, CPGrant{Database: db, Privileges: []string{PrivilegeAll}})
			}
		case rel == "cron/cron.conf":
			for _, r := range hestiaRecords(small(tr, rel)) {
				cmd := strings.NewReplacer("%quote%", "'", "%dots%", ":", "%spc%", " ").Replace(r["CMD"])
				line := strings.Join([]string{r["MIN"], r["HOUR"], r["DAY"], r["MONTH"], r["WDAY"], cmd}, " ")
				switch {
				case r["SUSPENDED"] == "yes":
					m.warn("cron job %q was suspended: not imported", line)
				case cronFieldsRe.MatchString(line):
					m.Cron = append(m.Cron, line)
				default:
					m.warn("cron job %q is not imported", line)
				}
			}
		case parts[0] == "dns" && !dnsWarned:
			dnsWarned = true
			m.warn("DNS zones are made from this server's template: records added in Hestia are not imported")
		}
	}
	if m.User == "" {
		return m, invalid("this is not a HestiaCP backup: no pam/passwd")
	}
	domains := sortedKeys(webs)
	if len(domains) == 0 {
		slices.Sort(mailDomains)
		domains = slices.Compact(mailDomains)
	}
	if len(domains) == 0 {
		return m, invalid("the backup has no web or mail domain")
	}
	m.MainDomain = domains[0]
	m.MainDocRoot = "web/" + m.MainDomain + "/public_html"
	if len(webs) == 0 {
		m.MainDocRoot = ""
	}
	seen := map[string]bool{}
	for _, d := range domains {
		seen[d] = true
	}
	for _, d := range domains {
		if d != m.MainDomain {
			m.Domains = append(m.Domains, CPDomain{Name: d, Kind: "addon", DocRoot: "web/" + d + "/public_html"})
		}
	}
	for _, d := range domains {
		for _, al := range webs[d].aliases {
			if al == "www."+d || seen[al] {
				continue
			}
			seen[al] = true
			m.Domains = append(m.Domains, CPDomain{Name: al, Kind: "alias", Parent: d})
		}
	}
	for _, d := range mailDomains {
		if !seen[d] {
			m.warn("mail domain %s has no website in the backup: add it before its mailboxes can be used", d)
		}
	}
	m.mailboxes(shadow, quotas)
	slices.SortFunc(m.DBUsers, func(a, b CPDBUser) int { return strings.Compare(a.Name, b.Name) })
	return m, nil
}

// hestiaHomeName maps an entry of an inner archive to the home; ok false drops it.
func hestiaHomeName(outer, inner string) (string, bool) {
	inner = strings.TrimPrefix(strings.TrimPrefix(path.Clean("/"+inner), "/"), "./")
	if inner == "" || inner == "." {
		return "", false
	}
	parts := strings.Split(outer, "/")
	first, _, _ := strings.Cut(inner, "/")
	switch parts[0] {
	case "web":
		if first == "logs" || first == "stats" {
			return "", false
		}
		return "web/" + parts[1] + "/" + inner, true
	case "mail":
		return cpMailPath("mail/" + parts[1] + "/" + inner)
	default: // user_dir
		switch first {
		case "web", "mail", "conf", "tmp", "backup", ".trash":
			return "", false
		}
		return inner, true
	}
}

// writeHestiaHomeTar writes the home of a Hestia backup as one clean tar.
func writeHestiaHomeTar(tr *tar.Reader, w io.Writer) error {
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
		parts := strings.Split(rel, "/")
		if hdr.Typeflag != tar.TypeReg || !hestiaHomeArchive(parts) {
			continue
		}
		inner, done, err := innerTar(tr, rel)
		if err != nil {
			return err
		}
		for {
			ih, err := inner.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				done()
				return fmt.Errorf("%s: %w", rel, err)
			}
			if name, ok := hestiaHomeName(rel, ih.Name); ok {
				if err := copyEntry(tw, ih, name, inner); err != nil {
					done()
					return err
				}
			}
		}
		done()
	}
	return tw.Close()
}

// restoreHestiaHome unpacks a Hestia backup's home as the account.
func (a *Accounts) restoreHestiaHome(ctx context.Context, name, username string) error {
	tr, done, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer done()
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeHestiaHomeTar(tr, pw)) }()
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

// restoreHestiaDatabase loads db/<from>/<from>.mysql.sql.zst (or .gz) into a database.
func (a *Accounts) restoreHestiaDatabase(ctx context.Context, my *MySQL, run *execx.Runner, name, username, from, to string) error {
	tr, done, err := a.openImport(name)
	if err != nil {
		return err
	}
	defer done()
	base := "db/" + from + "/" + from + ".mysql.sql"
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return invalid("the backup has no dump of %s", from)
		}
		if err != nil {
			return fmt.Errorf("find the dump of %s: %w", from, err)
		}
		rel := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if hdr.Typeflag != tar.TypeReg || rel != base+".zst" && rel != base+".gz" {
			continue
		}
		var src io.Reader
		if strings.HasSuffix(rel, ".zst") {
			zr, err := zstd.NewReader(bufio.NewReaderSize(tr, 1<<20), zstd.WithDecoderMaxMemory(256<<20))
			if err != nil {
				return err
			}
			defer zr.Close()
			src = zr
		} else {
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
