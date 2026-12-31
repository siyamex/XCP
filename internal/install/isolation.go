package install

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/siyamex/XCP/internal/agent"
)

// The loopback is shared by everyone on the server, so services that listen there for XCP's own use are closed to the hosting accounts (ADR-0266).
const (
	IsolationFile = "/etc/xcp/isolation.nft"
	isolationUnit = "xcp-isolation.service"

	// Redis; Rspamd's proxy, scanner, controller and fuzzy workers; Mailman's API and LMTP; Radicale; PowerDNS' API; BIND's control port.
	internalPorts = "953, 5232, 6379, 8001, 8024, 8081, 11332-11335"
	// What Apache passes on for the panel: the home page, the panel and the mail set-up answers.
	apachePorts = "880, 881, 2444"
)

// renderIsolation writes the nft script. Accounts are UID 10000 to 59999, and their containers' users 100000 and up. The web server is held back
// too: a [P] rule in a customer's .htaccess makes it ask on the customer's behalf. It is a table of its own, on whether the firewall is on or not.
func renderIsolation(webUID int) string {
	s := "# Managed by XCP (xcp-install; ADR-0266). Changes are overwritten.\n" +
		"table inet xcp_isolation\ndelete table inet xcp_isolation\ntable inet xcp_isolation {\n" +
		"\tchain output {\n\t\ttype filter hook output priority 0; policy accept;\n\t\toifname != \"lo\" accept\n" +
		"\t\tmeta skuid { 10000-59999, 100000-4294967294 } tcp dport { " + internalPorts + ", " + apachePorts + " } reject with tcp reset\n"
	if webUID > 0 {
		s += "\t\tmeta skuid " + strconv.Itoa(webUID) + " tcp dport { " + internalPorts + " } reject with tcp reset\n"
	}
	return s + "\t}\n}\n"
}

func (in *installer) isolation(ctx context.Context) error {
	if in.o.DryRun {
		in.logf("    would close the internal ports %s to hosting accounts", internalPorts)
		return nil
	}
	webUID, _, err := in.o.Sys.LookupIDs("www-data")
	if err != nil {
		if !in.o.NoWeb {
			return fmt.Errorf("the web server's user: %w", err)
		}
		webUID = 0
	}
	if !in.o.NoWeb {
		for _, v := range in.o.Sys.PHPFPMVersions() {
			pools := "/etc/php/" + v + "/fpm/pool.d"
			if err := os.MkdirAll(in.path(pools), 0o755); err != nil { //nolint:gosec // G301: like the rest of /etc
				return err
			}
			wrote, err := in.writeFile(pools+"/"+agent.DefaultPool, agent.DefaultPoolConf(v), 0o644, rootRoot, false)
			if err != nil {
				return err
			}
			if wrote {
				if err := in.o.Sys.Systemctl(ctx, "reload-or-restart", "php"+v+"-fpm.service"); err != nil {
					return err
				}
			}
		}
	}
	if _, err := in.writeFile(IsolationFile, []byte(renderIsolation(webUID)), 0o644, rootRoot, false); err != nil {
		return err
	}
	if err := in.o.Sys.Systemctl(ctx, "enable", isolationUnit); err != nil {
		return err
	}
	// Always loaded again: the script replaces the table in one step, and something may have flushed it.
	return in.o.Sys.Systemctl(ctx, "restart", isolationUnit)
}
