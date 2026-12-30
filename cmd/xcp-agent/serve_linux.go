//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/config"
	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/hostinfo"
	"github.com/siyamex/XCP/internal/version"
)

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if os.Geteuid() != 0 {
		return errors.New("must run as root")
	}
	apiUID, apiGID, err := lookupUser(cfg.Agent.APIUser)
	if err != nil {
		return err
	}

	allowed := []string{agent.SievecPath, agent.DoveadmPath, agent.SystemctlPath, agent.UseraddPath, agent.UsermodPath, agent.UserdelPath, agent.PkillPath, agent.SetquotaPath, agent.ApachectlPath, agent.SystemdRunPath, agent.MariaDBDumpPath, agent.JournalctlPath, agent.MariaDBClientPath, agent.HostnamectlPath, agent.TimedatectlPath, agent.NftPath, agent.SSHDPath, agent.PostqueuePath, agent.PostsuperPath, agent.PureFTPWhoPath, agent.GoAccessPath, agent.ChpasswdPath, agent.RclonePath, agent.GroupaddPath, agent.GpasswdPath, agent.DpkgStatoverridePath, agent.NginxBin, agent.RunuserPath, agent.PsqlPath, agent.PgDumpPath, agent.NodePath, agent.Python3Path, agent.RubyPath, agent.BundlePath, agent.PodmanPath, agent.TarPath, agent.RedisCLIPath, agent.PostconfPath, agent.DoveconfPath, agent.GroupmodPath, agent.AptGetPath, agent.AptCachePath, agent.UpdateAlternativesPath, agent.MariaDBUpgradePath, agent.NamedCheckzonePath, agent.NamedCheckconfPath, agent.RndcPath}
	allowed = append(allowed, agent.PHPFPMPaths()...)
	for _, c := range agent.ValidatorCommands {
		allowed = append(allowed, c.Path)
	}
	runner, err := execx.NewRunner(allowed...)
	if err != nil {
		return err
	}

	dirs := cfg.Agent.ManagedDirs
	if len(dirs) == 0 {
		dirs = agent.DefaultManagedDirs
	}
	for _, d := range dirs {
		// Services (Apache, nginx) must read generated configs, so these stay world-readable.
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // G301: see above
			return fmt.Errorf("create managed dir: %w", err)
		}
	}
	files, err := agent.NewFiles(dirs, agent.ExecConfigCheck(runner))
	if err != nil {
		return err
	}

	lis, err := listenSocket(cfg.Agent.Socket, apiGID)
	if err != nil {
		return err
	}

	hostname, _ := os.Hostname()
	hostCert, hostKey := cfg.API.HostCertFiles()
	hc := &agent.HostCert{CertFile: hostCert, KeyFile: hostKey, Group: cfg.Agent.APIUser}
	allowedUIDs := []uint32{0, apiUID}
	gs := grpc.NewServer(
		grpc.Creds(agentrpc.PeerCredentials(allowedUIDs)),
		grpc.UnaryInterceptor(agentrpc.ServerInterceptor(log, allowedUIDs)),
		grpc.StreamInterceptor(agentrpc.ServerStreamInterceptor(log, allowedUIDs)),
		grpc.MaxRecvMsgSize(16<<20), // the firewall's country networks
	)
	crons := &agent.Cron{
		Run: runner, FragmentDir: agent.CronFragmentDir, StateDir: agent.CronStateDir,
		HomesRoot: cfg.Paths.HomesRoot, Log: log,
	}
	go crons.Loop(ctx)
	pg := &agent.PostgreSQL{
		Run: runner, Services: agent.Systemctl{Run: runner},
		Adminer: agent.AdminerFile, TicketDir: agent.PMATicketDir, TicketUser: agent.PMAUser,
	}
	my := &agent.MySQL{
		Server: agent.MariaDBServer, Socket: agent.MySQLSocket,
		TicketDir: agent.PMATicketDir, TicketUser: agent.PMAUser, VersionFile: agent.PMAVersionFile,
		Services: agent.Systemctl{Run: runner}, Run: runner,
	}
	if err := my.LoadServers(); err != nil {
		return err
	}
	backups := &agent.Backups{
		Run: runner, Dir: agent.BackupDir, HomesRoot: cfg.Paths.HomesRoot, Version: version.Version, PG: pg, MySQL: my,
		CalendarDir: agent.CalendarRoot, CalendarUser: "radicale", // calendars go with account backups (ADR-0165)
	}
	srv := &agentrpc.Server{
		Run: runner, // journalctl, for the controller's reading of this machine's mail log (ADR-0161)
		Services: agent.Services{
			Registry: agent.NewServiceRegistry(agent.UbuntuServices()),
			Manager:  agent.Systemctl{Run: runner},
			Run:      runner,
		},
		HostInfo:   &agent.HostInfo{Proc: agent.ProcDir, OSRelease: agent.OSReleaseFile, DpkgStatus: agent.DpkgStatusFile, HomesRoot: cfg.Paths.HomesRoot, Version: version.Version, Localtime: agent.LocaltimeFile},
		MailQueue:  &agent.MailQueue{Run: runner},
		Firewall:   &agent.Firewall{Run: runner, Bin: agent.NftPath, File: agent.FirewallFile},
		HostConfig: &agent.HostConfig{Run: runner, HostsFile: agent.HostsFile, AptConfDir: agent.AptConfDir, ZoneInfo: agent.ZoneInfoDir},
		Files:      files,
		Accounts: &agent.Accounts{
			Run: runner, HomesRoot: cfg.Paths.HomesRoot, UnitDir: "/etc/systemd/system",
			WebGroup: "www-data", Services: agent.Systemctl{Run: runner},
		},
		Web: &agent.Web{
			Run: runner, Services: agent.Systemctl{Run: runner}, HomesRoot: cfg.Paths.HomesRoot,
			VhostDir: "/etc/apache2/xcp/vhosts", WildcardDir: "/etc/apache2/xcp/wildcards", PHPDir: "/etc/php",
			CertDir:      "/etc/xcp/ssl/sites",
			AuthFileDir:  "/etc/xcp/webauth",
			SuspendedDir: "/var/www/xcp-suspended",
			LogDir:       "/var/log/apache2/xcp", WebUser: "www-data",
			Interfaces: hostinfo.ServerIPs, DefaultCert: cfg.API.TLSCert, DefaultKey: cfg.API.TLSKey,
		},
		DNS:       dnsDriver(cfg, runner),
		HostCert:  hc,
		Overrides: &agent.Overrides{Run: runner, Services: agent.Systemctl{Run: runner}},
		Hooks:     &agent.Hooks{},
		Trees:     &agent.TreeCopier{HomesRoot: cfg.Paths.HomesRoot},
		Mail: &agent.Mail{
			Postfix: agent.PostfixBinary, FragmentDir: agent.MailFragmentDir, SettingsFile: agent.MailSettingsFile,
			PostfixDir: agent.PostfixConfDir, DovecotDir: agent.DovecotXCPDir, DKIMDir: agent.RspamdDKIMDir,
			RspamdDir: agent.RspamdConfDir, HomesRoot: cfg.Paths.HomesRoot, HostCert: hc,
			PanelCert: cfg.API.TLSCert, PanelKey: cfg.API.TLSKey, Services: agent.Systemctl{Run: runner},
			Run: runner, SieveDir: agent.DovecotSieveDir, WebmailState: agent.WebmailStateFile,
			WebmailTickets: agent.WebmailTicketDir, WebmailUser: agent.WebmailUser, CalendarDir: agent.CalendarRoot,
			LimitsDir: agent.MailLimitsDir, LimitsGroup: cfg.Agent.APIUser,
		},
		Cron:    crons,
		Backups: backups,
		Remote:  &agent.Remote{Backups: backups},
		FTP: &agent.FTP{
			Binary: agent.FTPBinary, FragmentDir: agent.FTPFragmentDir, ConfFile: agent.FTPConfFile,
			HomesRoot: cfg.Paths.HomesRoot, HostCert: hc, PanelCert: cfg.API.TLSCert, PanelKey: cfg.API.TLSKey,
			Services: agent.Systemctl{Run: runner}, Run: runner, VhostDir: agent.FTPVhostDir,
		},
		MySQL:      my,
		PostgreSQL: pg,
		Version:    version.Version,
		Hostname:   hostname,
		Log:        log,
	}
	agentv1.RegisterAgentServiceServer(gs, srv)

	errc := make(chan error, 2)
	go func() { errc <- gs.Serve(lis) }()
	if n := cfg.Agent.Node; n.Connect != "" { // a node behind NAT: it dials the panel and answers the panel's calls on that connection (ADR-0154)
		tc, err := agentrpc.ReverseTLS(n.Cert, n.Key, n.ClientCA)
		if err != nil {
			return fmt.Errorf("agent.node: %w", err)
		}
		rs := grpc.NewServer(agentrpc.ReverseServerOptions(log)...)
		srv.NodeCerts = &agentrpc.NodeCerts{Cert: n.Cert, Key: n.Key, CA: n.ClientCA}
		agentv1.RegisterAgentServiceServer(rs, srv)
		rctx, stopReverse := context.WithCancel(ctx)
		defer stopReverse()
		go agentrpc.ReverseLoop(rctx, log, n.Connect, tc, rs)
		defer rs.Stop()
		log.Info("xcp-agent dials its panel", "address", n.Connect)
	}
	if n := cfg.Agent.Node; n.Listen != "" { // a node: the panel that manages it calls over the network, with its certificate
		creds, err := agentrpc.NodeServerCreds(n.Cert, n.Key, n.ClientCA)
		if err != nil {
			return fmt.Errorf("agent.node: %w", err)
		}
		ns := grpc.NewServer(grpc.Creds(creds), grpc.UnaryInterceptor(agentrpc.NodeUnaryInterceptor(log)), grpc.StreamInterceptor(agentrpc.NodeStreamInterceptor(log)), grpc.MaxRecvMsgSize(16<<20))
		srv.NodeCerts = &agentrpc.NodeCerts{Cert: n.Cert, Key: n.Key, CA: n.ClientCA}
		agentv1.RegisterAgentServiceServer(ns, srv)
		nl, err := net.Listen("tcp", n.Listen)
		if err != nil {
			return fmt.Errorf("agent.node.listen: %w", err)
		}
		go func() { errc <- ns.Serve(nl) }()
		defer ns.Stop()
		log.Info("xcp-agent listening for its panel", "address", n.Listen)
	}
	log.Info("xcp-agent listening", "socket", cfg.Agent.Socket, "api_user", cfg.Agent.APIUser, "version", version.Version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("xcp-agent shutting down")
	done := make(chan struct{})
	go func() { gs.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		log.Warn("graceful stop timed out; forcing")
		gs.Stop()
	}
	return nil
}

func lookupUser(name string) (uid, gid uint32, err error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, fmt.Errorf("agent.api_user %q: %w", name, err)
	}
	uid64, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid64, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err := errors.Join(err1, err2); err != nil {
		return 0, 0, fmt.Errorf("agent.api_user %q: %w", name, err)
	}
	if uid64 == 0 {
		return 0, 0, fmt.Errorf("agent.api_user %q must not be root", name)
	}
	return uint32(uid64), uint32(gid64), nil
}

// listenSocket creates the agent socket: directory 0750 and socket 0660,
// both owned by root with the API user's group. File permissions are the
// first barrier; SO_PEERCRED checks are the second.
func listenSocket(path string, gid uint32) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	if err := os.Chown(dir, 0, int(gid)); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o750); err != nil { //nolint:gosec // G302: directory, group must traverse
		return nil, err
	}
	// Remove a stale socket from a previous run, but never anything else.
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	lis, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.Chown(path, 0, int(gid)), os.Chmod(path, 0o660)); err != nil { //nolint:gosec // G302: socket must be group-writable for the API user
		lis.Close()
		return nil, err
	}
	return lis, nil
}

// dnsDriver is BIND on a server the installer set up for it (its zone list exists), else PowerDNS.
func dnsDriver(cfg config.Config, run *execx.Runner) agent.DNSDriver {
	if _, err := os.Stat(agent.BindConf); err == nil {
		return &agent.Bind{Run: run}
	}
	return &agent.DNS{URL: agent.PDNSURL, KeyFile: cfg.Paths.PDNSKeyFile()}
}
