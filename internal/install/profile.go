package install

import (
	"fmt"
	"strings"
)

// Profile is a named set of the server's roles (ADM-SRV-09, ADR-0092). The panel
// itself, its agent and its database are on every server; a profile says which
// of the services XCP installs next to them.
type Profile struct {
	Name    string
	Summary string
	Web     bool // Apache, PHP-FPM
	DNS     bool // PowerDNS
	DB      bool // MariaDB, phpMyAdmin
	Mail    bool // Postfix, Dovecot, Rspamd
	FTP     bool // Pure-FTPd
}

// Profiles lists them, smallest first.
var Profiles = []Profile{
	{Name: "minimal", Summary: "the panel and its agent only; no hosting services"},
	{Name: "web", Summary: "websites, databases and FTP; DNS and mail are elsewhere", Web: true, DB: true, FTP: true},
	{Name: "mail", Summary: "the mail server only", Mail: true},
	{Name: "dns", Summary: "the DNS server only", DNS: true},
	{Name: "full", Summary: "everything XCP manages", Web: true, DNS: true, DB: true, Mail: true, FTP: true},
}

// ProfileByName finds one; the name is case-insensitive.
func ProfileByName(name string) (Profile, error) {
	for _, p := range Profiles {
		if strings.EqualFold(p.Name, name) {
			return p, nil
		}
	}
	names := make([]string, len(Profiles))
	for i, p := range Profiles {
		names[i] = p.Name
	}
	return Profile{}, fmt.Errorf("unknown profile %q (one of %s)", name, strings.Join(names, ", "))
}

// Apply sets the options' role switches to the profile's. Roles are only
// added by installing; the installer never removes a service that is there.
func (p Profile) Apply(o *Options) {
	o.NoWeb, o.NoDNS, o.NoDB, o.NoMail, o.NoFTP = !p.Web, !p.DNS, !p.DB, !p.Mail, !p.FTP
}

// Roles lists the roles the profile installs, for the installer's summary.
func (p Profile) Roles() []string {
	var r []string
	for _, x := range []struct {
		on   bool
		name string
	}{{p.Web, "web"}, {p.DB, "db"}, {p.FTP, "ftp"}, {p.Mail, "mail"}, {p.DNS, "dns"}} {
		if x.on {
			r = append(r, x.name)
		}
	}
	return r
}
