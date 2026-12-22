package install

import "github.com/siyamex/XCP/internal/osinfo"

// RHELFamily tells whether /etc/os-release names a system of the RHEL family XCP installs on (ADR-0167): AlmaLinux 9, Rocky Linux 9.
func RHELFamily(osRelease string) bool { return osinfo.RHELFamily(osRelease) }

// RHELMissing names what was asked for that XCP does not install on the RHEL family yet (ADR-0168): mailing lists (Mailman is not packaged there)
// and the BIND driver (PowerDNS is).
func RHELMissing(o Options) []string {
	var out []string
	if o.MailingLists {
		out = append(out, "--mailing-lists")
	}
	if !o.NoDNS && !o.Node && o.DNSDriver == "bind" {
		out = append(out, "--dns-driver bind")
	}
	return out
}
