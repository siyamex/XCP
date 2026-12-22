// Command xcp-install sets up XCP on a fresh Ubuntu 24.04 server.
// It is safe to run again: it upgrades binaries and keeps config, keys,
// certificate and data (see internal/install).
//
//	sudo ./xcp-install [--hostname panel.example.com] [--admin-user admin] [--dry-run]
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/siyamex/XCP/internal/hostinfo"
	"github.com/siyamex/XCP/internal/install"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/version"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "xcp-install:", err)
		os.Exit(1)
	}
}

func run() error {
	exe, _ := os.Executable()
	host, _ := os.Hostname()
	from := flag.String("from", filepath.Dir(exe), "directory containing xcp-agent, xcp-api and xcpctl")
	hostname := flag.String("hostname", host, "server hostname, used in the panel URL and certificate")
	adminUser := flag.String("admin-user", "admin", "username of the first admin (only if no login exists)")
	pwStdin := flag.Bool("admin-password-stdin", false, "read the first admin's password from stdin instead of generating one")
	dryRun := flag.Bool("dry-run", false, "show what would change, change nothing")
	skipOS := flag.Bool("skip-os-check", false, "install on an OS other than Ubuntu 24.04 (unsupported)")
	noWeb := flag.Bool("no-web", false, "do not install Apache and PHP-FPM")
	noDNS := flag.Bool("no-dns", false, "do not install PowerDNS")
	dnsDriver := flag.String("dns-driver", "", "DNS server: powerdns (the default) or bind; a server keeps the one it has")
	mailingLists := flag.Bool("mailing-lists", false, "install Mailman 3 for mailing lists (needs the mail server; a server that has it keeps it)")
	node := flag.Bool("node", false, "set this server up as a node of another XCP panel: the agent, web, database and FTP servers, no panel")
	nodeBundle := flag.String("node-bundle", "", "with --node: the bundle (node-bundle.json) the panel made when the node was added")
	noDB := flag.Bool("no-db", false, "do not install MariaDB and phpMyAdmin")
	noMail := flag.Bool("no-mail", false, "do not install the mail server (Postfix, Dovecot, Rspamd)")
	noFTP := flag.Bool("no-ftp", false, "do not install the FTP server (Pure-FTPd)")
	profileName := flag.String("profile", "", "server profile: minimal, web, mail, dns or full (default: everything, less any --no-* flag); use list to show them")
	flag.Parse()
	if strings.EqualFold(*profileName, "list") {
		for _, p := range install.Profiles {
			fmt.Println(p.Name + strings.Repeat(" ", max(1, 9-len(p.Name))) + p.Summary)
		}
		return nil
	}
	roles := install.Options{NoWeb: *noWeb, NoDNS: *noDNS, NoDB: *noDB, NoMail: *noMail, NoFTP: *noFTP}
	if *profileName != "" {
		p, err := install.ProfileByName(*profileName)
		if err != nil {
			return fmt.Errorf("--profile: %w", err)
		}
		p.Apply(&roles)
		// A --no-* flag still takes a role out of the profile.
		roles.NoWeb, roles.NoDNS, roles.NoDB, roles.NoMail, roles.NoFTP = roles.NoWeb || *noWeb, roles.NoDNS || *noDNS, roles.NoDB || *noDB, roles.NoMail || *noMail, roles.NoFTP || *noFTP
	}

	fmt.Printf("XCP installer %s\n\n", version.Version)
	if err := preflight(*dryRun, *skipOS); err != nil {
		return err
	}
	if b, err := os.ReadFile("/etc/os-release"); err == nil && install.RHELFamily(string(b)) {
		r := roles
		r.DNSDriver, r.MailingLists = *dnsDriver, *mailingLists
		if err := rhelReady(r, *node, *dryRun); err != nil {
			return err
		}
	}
	h, err := validate.Domain(*hostname)
	if err != nil {
		return fmt.Errorf("--hostname: %w (pass a fully qualified name like panel.example.com)", err)
	}
	if err := validate.Username(*adminUser); err != nil && *adminUser != "admin" && *adminUser != "root" {
		return fmt.Errorf("--admin-user: %w", err)
	}
	var password string
	if *pwStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password from stdin: %w", err)
		}
		password = strings.TrimRight(line, "\r\n")
		if err := validate.Password(password); err != nil {
			return fmt.Errorf("admin password: %w", err)
		}
	}
	sys, err := install.NewLinuxSystem()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ips := hostinfo.ServerIPs()
	res, err := install.Run(ctx, install.Options{
		Root: "/", BinDir: *from, Hostname: h, IPs: ips,
		AdminUser: *adminUser, AdminPassword: password, NoWeb: roles.NoWeb, NoDNS: roles.NoDNS, NoDB: roles.NoDB, NoMail: roles.NoMail, NoFTP: roles.NoFTP, DNSDriver: *dnsDriver, Node: *node, NodeBundle: *nodeBundle, MailingLists: *mailingLists, DryRun: *dryRun, Out: os.Stdout, Sys: sys,
	})
	if err != nil {
		return err
	}
	if *dryRun {
		fmt.Printf("\nDry run: %d change(s) planned, nothing was changed.\n", len(res.Changed))
		return nil
	}

	fmt.Println("\nXCP is installed.")
	fmt.Printf("\n  Panel:     %s\n", res.URL)
	for _, ip := range ips {
		fmt.Printf("             https://%s:%d\n", formatHost(ip), install.PanelPort)
	}
	switch {
	case res.GeneratedPassword != "":
		fmt.Printf("  Username:  %s\n  Password:  %s\n", *adminUser, res.GeneratedPassword)
		fmt.Println("             (shown only now; you must change it at first login)")
	case res.AdminCreated:
		fmt.Printf("  Username:  %s (password as given)\n", *adminUser)
	default:
		fmt.Println("  Logins already existed; none were created.")
	}
	fmt.Println("\nThe panel certificate is self-signed, so browsers will warn until a")
	fmt.Println("real certificate is set up. Check this server any time with: sudo xcpctl doctor")
	return nil
}

func preflight(dryRun, skipOS bool) error {
	if runtime.GOOS != "linux" {
		return errors.New("xcp-install runs on Linux servers only")
	}
	if !dryRun && os.Geteuid() != 0 {
		return errors.New("run as root (sudo ./xcp-install)")
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil && !dryRun {
		return errors.New("systemd is not running; XCP needs systemd")
	}
	if !skipOS {
		b, err := os.ReadFile("/etc/os-release")
		if err != nil {
			return fmt.Errorf("cannot read /etc/os-release: %w", err)
		}
		if !supportedOS(string(b)) {
			return fmt.Errorf("this is %s %s; supported now: Ubuntu 24.04, Debian 12 and 13, AlmaLinux 9 and Rocky Linux 9 (use --skip-os-check to try anyway)",
				osField(string(b), "ID"), osField(string(b), "VERSION_ID"))
		}
	}
	return nil
}

// supportedOS reports whether /etc/os-release names a system XCP installs on: Ubuntu 24.04, Debian 12 (ADR-0157) or 13 (ADR-0169), AlmaLinux or Rocky Linux 9.
func supportedOS(osRelease string) bool {
	id, ver := osField(osRelease, "ID"), osField(osRelease, "VERSION_ID")
	return (id == "ubuntu" && ver == "24.04") || (id == "debian" && (ver == "12" || ver == "13")) || install.RHELFamily(osRelease)
}

func osField(osRelease, key string) string {
	for _, line := range strings.Split(osRelease, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+"="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func formatHost(ip string) string {
	if strings.Contains(ip, ":") {
		return "[" + ip + "]"
	}
	return ip
}

// rhelReady checks what AlmaLinux and Rocky Linux 9 need (ADR-0167, ADR-0168): what XCP does not install there yet left out, and SELinux not
// enforcing (XCP's layout under /home, /etc/apache2 and the Unix sockets has no SELinux policy yet).
func rhelReady(roles install.Options, node, dryRun bool) error {
	roles.Node = node
	if miss := install.RHELMissing(roles); len(miss) > 0 {
		return fmt.Errorf("on AlmaLinux and Rocky Linux 9, XCP does not install this yet: leave out %s", strings.Join(miss, " and "))
	}
	if b, err := os.ReadFile("/sys/fs/selinux/enforce"); err == nil && strings.TrimSpace(string(b)) == "1" && !dryRun {
		return errors.New("SELinux is enforcing; XCP needs it permissive for now: run setenforce 0 and set SELINUX=permissive in /etc/selinux/config")
	}
	return nil
}
