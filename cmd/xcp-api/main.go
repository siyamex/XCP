// Command xcp-api serves the XCP REST API and the web UI. It runs as
// the unprivileged "xcp" user and reaches root only through xcp-agent
// (01-architecture.md §1). Admin tasks live in xcpctl.
package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/advisor"
	agentpkg "github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc"
	agentv1 "github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/alerts"
	"github.com/siyamex/XCP/internal/announcements"
	"github.com/siyamex/XCP/internal/app"
	"github.com/siyamex/XCP/internal/appinstall"
	"github.com/siyamex/XCP/internal/apptools"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/billing"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/calendar"
	"github.com/siyamex/XCP/internal/config"
	"github.com/siyamex/XCP/internal/cronjobs"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/dbservers"
	"github.com/siyamex/XCP/internal/dbupgrade"
	"github.com/siyamex/XCP/internal/dnsprovider"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/files"
	"github.com/siyamex/XCP/internal/firewall"
	"github.com/siyamex/XCP/internal/ftp"
	"github.com/siyamex/XCP/internal/fwcfg"
	"github.com/siyamex/XCP/internal/gitdeploy"
	"github.com/siyamex/XCP/internal/hooks"
	"github.com/siyamex/XCP/internal/httpapi"
	"github.com/siyamex/XCP/internal/importer"
	"github.com/siyamex/XCP/internal/ips"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/languages"
	"github.com/siyamex/XCP/internal/lists"
	"github.com/siyamex/XCP/internal/logd"
	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/malware"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/mofh"
	"github.com/siyamex/XCP/internal/nodes"
	"github.com/siyamex/XCP/internal/nodetraffic"
	"github.com/siyamex/XCP/internal/offered"
	"github.com/siyamex/XCP/internal/phpversions"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/plugins"
	"github.com/siyamex/XCP/internal/prefs"
	"github.com/siyamex/XCP/internal/rediscache"
	"github.com/siyamex/XCP/internal/resellers"
	"github.com/siyamex/XCP/internal/resources"
	"github.com/siyamex/XCP/internal/samlsso"
	"github.com/siyamex/XCP/internal/search"
	"github.com/siyamex/XCP/internal/serverinfo"
	"github.com/siyamex/XCP/internal/serversettings"
	"github.com/siyamex/XCP/internal/site"
	"github.com/siyamex/XCP/internal/skeletons"
	"github.com/siyamex/XCP/internal/sshkeys"
	"github.com/siyamex/XCP/internal/ssl"
	"github.com/siyamex/XCP/internal/sso"
	"github.com/siyamex/XCP/internal/staff"
	"github.com/siyamex/XCP/internal/stats"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/support"
	"github.com/siyamex/XCP/internal/team"
	"github.com/siyamex/XCP/internal/terminal"
	"github.com/siyamex/XCP/internal/tickets"
	"github.com/siyamex/XCP/internal/transfer"
	"github.com/siyamex/XCP/internal/uptime"
	"github.com/siyamex/XCP/internal/version"
	"github.com/siyamex/XCP/internal/waf"
	"github.com/siyamex/XCP/internal/webapps"
	"github.com/siyamex/XCP/internal/webdisk"
	"github.com/siyamex/XCP/internal/webhooks"
	"github.com/siyamex/XCP/internal/wpmanager"
	"github.com/siyamex/XCP/internal/zones"
	"github.com/siyamex/XCP/web"
)

func main() {
	if err := serve(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "xcp-api:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("xcp-api", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath, "path to xcp.toml")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version.Version)
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := app.Open(ctx, *configPath)
	if err != nil {
		return err
	}
	defer a.Close()

	if a.Cfg.API.InsecureDevHTTP {
		if err := requireLoopback(a.Cfg.API.Listen); err != nil {
			return err
		}
		a.Log.Warn("serving plain HTTP (api.insecure_dev_http): development only")
	}
	agent, closer, err := agentrpc.Connect(a.Cfg.Agent)
	if err != nil {
		return err
	}
	defer closer.Close()
	nodesSvc := nodes.NewService(a.DB, a.Audit, a.Box, version.Version)
	nodesSvc.Log = a.Log
	defer nodesSvc.Close()
	if addr := a.Cfg.API.NodeListen; addr != "" { // nodes behind NAT dial this (ADR-0154)
		go func() {
			if err := nodesSvc.ServeReverse(ctx, addr); err != nil {
				a.Log.Error("the listener for nodes that dial the panel stopped", "address", addr, "err", err)
			}
		}()
		a.Log.Info("listening for nodes that dial the panel", "address", addr)
	}
	forgetNode := func(string) {}
	if !a.Cfg.Agent.Fake { // calls about an account go to the node it lives on (none, until the admin adds one)
		cc, localCloser, err := agentrpc.DialConn(a.Cfg.Agent.Socket)
		if err != nil {
			return err
		}
		defer localCloser.Close()
		rt := nodesSvc.Router(cc)
		forgetNode = rt.Forget
		agent = agentv1.NewAgentServiceClient(rt)
	}
	if a.Cfg.Agent.Fake {
		a.Log.Warn("using the in-memory fake agent (agent.fake): nothing is changed on this system")
	}
	if err := a.Plans.EnsureDefaults(ctx); err != nil {
		return fmt.Errorf("create default package: %w", err)
	}
	if n, err := a.DB.CountLogins(ctx); err == nil && n == 0 {
		a.Log.Warn("no logins yet; create the first admin with: xcpctl admin create --username admin")
	}

	// Jobs run in this process for now (ADR-0003); the queue is persistent,
	// so a separate xcp-worker can take over later without changes.
	queue := jobs.NewQueue(a.DB)
	zs := zones.NewService(a.DB, a.Audit, a.Plans, queue, agent, net.DefaultResolver)
	if err := zs.EnsureDefaults(ctx); err != nil {
		return fmt.Errorf("store default DNS settings: %w", err)
	}
	doms := domains.NewService(a.DB, a.Audit, a.Plans, queue, agent, zs, net.DefaultResolver, a.DomainKey)
	accts := accounts.NewService(a.DB, a.Audit, a.Auth, a.Plans, queue, agent, doms, zs)
	hks := hooks.NewService(agent, queue, a.Audit)
	accts.SetHooks(hks)
	ipsvc := ips.NewService(a.DB, a.Audit, zs, doms)
	dbs := databases.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Box)
	accts.Attach("databases", dbs)
	fls := files.NewService(a.DB, a.Audit, a.Plans, agent, agentpkg.UserHelperSocket)
	terms := terminal.NewService(a.DB, a.Audit, a.Plans, agent, agentpkg.UserTerminalSocket)
	certs := ssl.NewService(a.DB, a.Audit, a.Plans, queue, agent, doms, zs, a.Box, net.DefaultResolver,
		ssl.Options{PanelCert: a.Cfg.API.TLSCert, ChallengeDir: ssl.ChallengeDir})
	// With a web server in front (ADR-0260) the server's own name needs no port; a reseller's panel name still does.
	frontKey, _ := os.ReadFile(filepath.Join(a.Cfg.Paths.SecretsDir, config.FrontKeyName))
	panelURL := func(ctx context.Context, host string) string {
		own := hostnameOf(ctx, certs)
		if host == "" {
			host = own
		}
		if len(frontKey) > 0 && strings.EqualFold(host, own) {
			return "https://" + host
		}
		return "https://" + host + ":" + strconv.Itoa(listenPort(a.Cfg.API.Listen))
	}
	mails := mail.NewService(a.DB, a.Audit, a.Plans, queue, agent, zs, a.Box, net.DefaultResolver, certs)
	accts.Attach("mail", mails)
	mailHook := func(ctx context.Context, tx *sql.Tx, by, accountID string) error {
		_, err := mails.EnqueueApply(ctx, tx, by, accountID)
		return err
	}
	ftps := ftp.NewService(a.DB, a.Audit, a.Plans, queue, agent, certs)
	accts.Attach("ftp", ftps)
	crons := cronjobs.NewService(a.DB, a.Audit, a.Plans, queue, agent)
	tools := apptools.NewService(a.DB, a.Audit, a.Plans, queue, agent)
	gits := gitdeploy.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Box)
	accts.Attach("cron", crons)
	sshs := sshkeys.NewService(a.DB, a.Audit, a.Plans, queue, agent, certs.Hostname)
	accts.Attach("ssh", sshs)
	apps := webapps.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Box, doms)
	installer, err := appinstall.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Box, dbs)
	if err != nil {
		return fmt.Errorf("app recipes: %w", err)
	}
	wps := wpmanager.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Box)
	imps := importer.NewService(a.DB, a.Audit, queue, agent, a.Box, importer.Services{Accounts: accts, Domains: doms, Databases: dbs, Mail: mails, Cron: crons})
	trs := transfer.NewService(a.DB, a.Audit, queue, agent, a.Box, imps)
	accts.Attach("apps", apps)
	sts := stats.NewService(a.DB, a.Plans, agent)
	bks := backups.NewService(a.DB, a.Audit, a.Plans, queue, agent)
	installer.UseCron(crons)
	installer.UseSites(doms)
	installer.UseBackup(func(ctx context.Context, c auth.Client, p *auth.Principal, accountID string) (string, error) {
		b, err := bks.CreatePartial(ctx, c, p, accountID, []string{"files", "databases"})
		return b.ID, err
	})
	svi := serverinfo.NewService(a.DB, a.Audit, queue, agent)
	msgs := messages.NewService(a.DB, a.Audit, queue, messages.SMTP{}, messages.Info{
		From: func(ctx context.Context) string {
			var e string
			_ = a.DB.GetSetting(ctx, "server.admin_email", &e)
			if e != "" {
				return e
			}
			return "noreply@" + hostnameOf(ctx, certs)
		},
		PanelURL: func(ctx context.Context) string {
			return panelURL(ctx, "")
		},
	}, a.Log)
	brand := branding.NewService(a.DB, a.Audit)
	brand.SetPanelHostPolicy(func(ctx context.Context, host string) error {
		if set, err := certs.Settings(ctx); err == nil && strings.EqualFold(set.Hostname, host) {
			return errors.New(host + " is this server's own name")
		}
		if _, err := a.DB.DomainByName(ctx, host); err == nil {
			return errors.New(host + " is the name of a website on this server")
		}
		return nil
	}, certs.QueueAutoSSL)
	skels := skeletons.NewService(a.DB, a.Audit)
	accts.UseSkeletons(skels.For)
	msgs.UseBranding(brand.Mail)
	msgs.UsePlans(a.Plans)
	diskUse := func(ctx context.Context) (map[string]int64, error) {
		st, err := agent.ServerStatus(ctx, &agentv1.ServerStatusRequest{})
		if err != nil {
			return nil, err
		}
		out := map[string]int64{}
		for _, x := range st.GetAccounts() {
			out[x.GetUsername()] = x.GetBytes()
		}
		return out, nil
	}
	msgs.UseDisk(diskUse)
	rss := resellers.NewService(a.DB, a.Audit, a.Auth, a.Plans)
	fws := firewall.NewService(a.DB, a.Audit, queue, agent, listenPort(a.Cfg.API.Listen))
	setts := serversettings.NewService(a.DB, a.Audit, agent, zs, certs, mails, version.Version)
	// Admin alerts (ADR-0044); they write as the panel's messages do.
	als := alerts.NewService(a.DB, a.Audit, queue, agent, a.Plans, a.Box, messages.SMTP{}, alerts.Info{
		Hostname: func(ctx context.Context) string { return hostnameOf(ctx, certs) },
		PanelURL: func(ctx context.Context) string {
			return panelURL(ctx, "")
		},
		From: func(ctx context.Context) string {
			var e string
			_ = a.DB.GetSetting(ctx, "server.admin_email", &e)
			if e != "" {
				return e
			}
			return "noreply@" + hostnameOf(ctx, certs)
		},
	}, a.Log)
	system := &auth.Principal{Login: &store.Login{ID: "system", Role: store.RoleAdmin}, Session: &store.Session{}}
	als.Updates = func(ctx context.Context) (string, bool, error) {
		u, err := setts.CheckUpdates(ctx, system)
		if err != nil {
			return "", false, err
		}
		if u.Error != "" {
			return "", false, nil // GitHub out of reach is no alert
		}
		return u.Latest, u.Available, nil
	}
	setts.SetHooks(accts.ApplyAll, a.Auth.SetSessionLimits, a.Auth.SetMFAPolicy)
	accts.UseDefaultTasks(func(ctx context.Context) int { return setts.Int(ctx, "security.max_processes") })
	setts.Start(ctx)
	doms.SetDefaults(setts.PHPDefaults)
	doms.SetUserDir(setts.UserDir)
	doms.SetPreviewDomain(setts.PreviewDomain)
	doms.SetPHPExtensionList(setts.PHPUserExtensions)
	wafs := waf.NewService(a.DB, a.Audit, a.Plans, agent, doms, setts.WAFDefault)
	doms.SetWAF(wafs.Vhosts)
	rds := rediscache.NewService(a.DB, a.Audit, a.Plans, queue, agent, a.Cfg.Paths.HomesRoot, setts.RedisMaxMB)
	accts.Attach("redis", rds)
	ress := resources.NewService(a.DB, a.Plans, agent)
	tms := team.NewService(a.DB, a.Audit, a.Auth)
	stf := staff.NewService(a.DB, a.Audit, a.Auth, httpapi.StaffAreaList)
	whs := webhooks.NewService(a.DB, a.Audit, queue, a.Box, a.Plans, a.Log)
	whs.UseDisk(diskUse)
	accts.OnActivated(func(ctx context.Context, acct *store.Account) {
		msgs.OnActivated(ctx, acct)
		whs.Emit(ctx, acct, webhooks.EventCreated, nil)
		if _, err := installer.AutoInstall(ctx, acct); err != nil { // the account is made; the customer can install the app themselves
			a.Log.Warn("the package's app was not installed", "account", acct.Username, "err", err)
		}
	})
	a.Plans.UseAutoApps(installer.CanAutoInstall)
	accts.OnStatus(func(ctx context.Context, a *store.Account, kind, reason string) {
		msgs.AccountEvent(ctx, a, kind, reason)
		switch kind {
		case messages.NoticeSuspended:
			whs.Emit(ctx, a, webhooks.EventSuspended, map[string]any{"reason": reason})
		case messages.NoticeUnsuspended:
			whs.Emit(ctx, a, webhooks.EventUnsuspended, nil)
		}
	})
	dbsrv := dbservers.NewService(a.DB, a.Audit, a.Box, agent)
	dbsrv.Log = a.Log
	accts.DefaultDBServer = dbsrv.DefaultID
	accts.Nodes = nodesSvc
	go func() { // the agent keeps the servers itself; this only makes it agree with the database after a restore or a copied file
		if err := dbsrv.Push(context.Background()); err != nil {
			a.Log.Warn("external database servers were not given to the agent", "err", err)
		}
	}()
	lsts := lists.NewService(a.DB, a.Audit, a.Plans, agent, lists.NewMailman())
	go lsts.ReconcileArchives(context.Background()) // lists made before archives existed archive nothing until their owner chooses (ADR-0158)
	accts.OnTerminated(func(ctx context.Context, a *store.Account) {
		whs.Emit(ctx, a, webhooks.EventTerminated, nil)
		lsts.PurgeAccount(ctx, a.ID, a.NodeID, a.Username)
	})
	storefront := billing.NewService(a.DB, a.Audit, queue, a.Box, accts, os.Getenv("XCP_STRIPE_API"), a.Log)
	storefront.UsePayPalAPI(os.Getenv("XCP_PAYPAL_API")) // tests and staging; empty for PayPal's own
	storefront.UseEvents(whs.EmitOwner)
	storefront.UseLimits(func(ctx context.Context, packageID, accountID string) (plans.Limits, error) {
		l, _, err := a.Plans.EntitlementsOf(ctx, packageID, accountID)
		return l, err
	})
	als.Store = storefront.AlertCounts
	free := offered.NewService(a.DB, a.Audit, net.DefaultResolver)
	free.Hostname = func(ctx context.Context) string { return hostnameOf(ctx, certs) }
	free.Addresses = func(ctx context.Context) []string {
		pt, _ := zs.Pointing(ctx, "")
		return slices.DeleteFunc([]string{pt.IPv4, pt.IPv6}, func(s string) bool { return s == "" })
	}
	doms.UseOffered(free.Check)
	storefront.UseOffered(free.Order)
	nodeTraffic := nodetraffic.New(a.DB, agent, a.Log)
	nodeTraffic.Brute = &logd.Brute{DB: a.DB, Queue: queue, Audit: a.Audit, Log: a.Log} // failed logins on the nodes ban too (ADR-0166)
	storefront.UseMail(func(ctx context.Context, to, subject, body string) error {
		return messages.SMTP{}.Send(ctx, "noreply@"+hostnameOf(ctx, certs), to, subject, body)
	})
	storefront.UseMailFiles(func(ctx context.Context, to, subject, body string, files []billing.MailFile) error {
		att := make([]messages.File, len(files))
		for i, f := range files {
			att[i] = messages.File{Name: f.Name, Type: f.Type, Data: f.Data}
		}
		return messages.SMTP{}.SendFiles(ctx, "noreply@"+hostnameOf(ctx, certs), to, subject, body, att)
	})
	a.Auth.UseResetMail(auth.ResetMail{ // self-service password reset (ADR-0205)
		Send: func(ctx context.Context, to, subject, body string) error {
			return messages.SMTP{}.Send(ctx, "noreply@"+hostnameOf(ctx, certs), to, subject, body)
		},
		PanelURL: func(ctx context.Context) string {
			return panelURL(ctx, "")
		},
	})
	mofhs := mofh.NewService(a.DB, a.Audit, a.Box, a.Log)
	dnsprov := dnsprovider.NewService(a.DB, a.Audit, queue, a.Box)
	dbup := dbupgrade.NewService(a.DB, a.Audit, queue, agent)
	phpv := phpversions.NewService(a.DB, a.Audit, queue, agent, setts)
	installer.UseDefaultPHP(setts.PHPDefaults)
	plug := plugins.NewService(a.DB, a.Audit, a.Cfg.Paths.StateDir+"/plugins")
	zs.AfterApply = dnsprov.ZoneChanged
	cal := calendar.NewService(a.DB, a.Plans, "")
	cal.Agent = agent // calendars of mailboxes on nodes go through the node's agent (ADR-0163)
	cal.Log = a.Log
	wds := webdisk.NewService(a.DB, a.Audit, a.Plans, fls)
	wds.Log = a.Log
	ssos := sso.New(a.DB, a.Audit, a.Auth, a.Box, a.Log)
	samls := samlsso.New(a.DB, a.Audit, a.Auth, a.Box, a.Log)
	tks := tickets.NewService(a.DB, a.Audit)
	tkFrom := func(ctx context.Context) string {
		var e string
		_ = a.DB.GetSetting(ctx, "server.admin_email", &e)
		if e != "" {
			return e
		}
		return "noreply@" + hostnameOf(ctx, certs)
	}
	tkURL := func(ctx context.Context) string {
		return panelURL(ctx, "")
	}
	tks.OnMessage = ticketNotifier(a.DB, msgs, tkFrom, tkURL, a.Log)
	tks.OnAssign = ticketAssigned(a.DB, tkFrom, tkURL, a.Log)
	upt := uptime.NewService(a.DB, a.Audit, a.Plans, msgs, a.Log)
	sup := support.NewService(a.DB, a.Audit, a.Auth, httpapi.StaffAreaList)
	advs := advisor.NewService(advisor.Deps{
		DB: a.DB, Audit: a.Audit, Agent: agent, Settings: setts,
		FirewallOn: func(ctx context.Context) (bool, error) {
			c, err := fwcfg.Load(ctx, a.DB, listenPort(a.Cfg.API.Listen))
			return c.Enabled, err
		},
		BackupScheduled: func(ctx context.Context) (bool, error) {
			sc, err := bks.GetSchedule(ctx, &auth.Principal{Login: &store.Login{Role: store.RoleAdmin}})
			return sc.Enabled, err
		},
		OutdatedApps: installer.Outdated,
	})
	mws := malware.NewService(a.DB, a.Audit, a.Plans, queue, agent, malware.Settings{Schedule: setts.MalwareScan, Quarantine: setts.MalwareQuarantine})
	doms.SetPool(setts.PoolDefaults)
	bks.SetRestoreDeps(accts, zs)
	svi.SetHooks(a.Auth.Reauth, func(ctx context.Context, by string) (map[string]int, error) {
		res := map[string]int{}
		var err error
		if res["accounts"], err = accts.ApplyAll(ctx, by); err != nil {
			return nil, err
		}
		all, err := a.DB.AllZones(ctx)
		if err != nil {
			return nil, err
		}
		if err := a.DB.Tx(ctx, func(tx *sql.Tx) error { return zs.Enqueue(ctx, tx, by, nil, all) }); err != nil {
			return nil, err
		}
		res["zones"] = len(all)
		if _, err := mails.EnqueueSettings(ctx, by); err != nil {
			return nil, err
		}
		res["mail"] = 1
		return res, nil
	})
	accts.Attach("backups", bks)
	accts.UseMove(accounts.MoveDeps{Snapshot: bks.Snapshot, SnapshotDatabases: bks.SnapshotDatabases, Forget: forgetNode, Lists: lsts.MoveAccount})
	// Removing a domain removes its mail addresses and FTP logins.
	doms.SetMailHook(func(ctx context.Context, tx *sql.Tx, by, accountID string) error {
		if err := mailHook(ctx, tx, by, accountID); err != nil {
			return err
		}
		_, err := ftps.EnqueueApply(ctx, tx, by, accountID)
		return err
	})
	zs.SetMailHook(mailHook)
	// A release that renders accounts differently applies them all once.
	if n, err := accts.ApplyAfterUpgrade(ctx); err != nil {
		a.Log.Error("queue the accounts' apply after an upgrade", "err", err)
	} else if n > 0 {
		a.Log.Info("applying all accounts after an upgrade", "accounts", n)
	}
	if n, err := zs.EnsureDomains(ctx); err != nil {
		a.Log.Error("give domains their DNS", "err", err)
	} else if n > 0 {
		a.Log.Info("set up DNS for existing domains", "domains", n)
	}
	// The rules in the kernel are those of the last apply: a new release may have others, and bans may have ended while the panel was off.
	if _, err := fwcfg.EnqueueApply(ctx, queue, ""); err != nil {
		a.Log.Error("queue the firewall", "err", err)
	}
	host, _ := os.Hostname()
	worker := jobs.NewWorker(queue, fmt.Sprintf("%s:%d", host, os.Getpid()), a.Log)
	accts.RegisterJobs(worker)
	hks.RegisterJobs(worker)
	doms.RegisterJobs(worker)
	zs.RegisterJobs(worker)
	certs.RegisterJobs(worker)
	dbs.RegisterJobs(worker)
	mails.RegisterJobs(worker)
	ftps.RegisterJobs(worker)
	crons.RegisterJobs(worker)
	tools.RegisterJobs(worker)
	gits.RegisterJobs(worker)
	apps.RegisterJobs(worker)
	installer.RegisterJobs(worker)
	storefront.RegisterJobs(worker)
	nodeTraffic.RegisterJobs(worker)
	wps.RegisterJobs(worker)
	imps.RegisterJobs(worker)
	trs.RegisterJobs(worker)
	rds.RegisterJobs(worker)
	mws.RegisterJobs(worker)
	ress.RegisterJobs(worker)
	ress.RegisterHistoryJobs(worker)
	upt.RegisterJobs(worker)
	whs.RegisterJobs(worker)
	dnsprov.RegisterJobs(worker)
	dbup.RegisterJobs(worker)
	phpv.RegisterJobs(worker)
	nodesSvc.RegisterJobs(worker)
	sshs.RegisterJobs(worker)
	bks.UseBox(a.Box)
	bks.RegisterJobs(worker)
	fws.RegisterJobs(worker)
	msgs.RegisterJobs(worker)
	als.RegisterJobs(worker)
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		_ = worker.Run(ctx)
	}()
	sched := jobs.NewScheduler(queue, a.Log)
	if err := storefront.Schedule(sched); err != nil {
		return err
	}
	if err := nodeTraffic.Schedule(sched); err != nil {
		return err
	}
	if err := zs.Schedule(sched); err != nil {
		return err
	}
	if err := certs.Schedule(sched); err != nil {
		return err
	}
	if err := dbs.Schedule(sched); err != nil {
		return err
	}
	if err := mails.Schedule(sched); err != nil {
		return err
	}
	if err := bks.Schedule(sched); err != nil {
		return err
	}
	if err := als.Schedule(sched); err != nil {
		return err
	}
	if err := msgs.Schedule(sched); err != nil {
		return err
	}
	if err := fws.Schedule(sched); err != nil {
		return err
	}
	if err := mws.Schedule(sched); err != nil {
		return err
	}
	if err := ress.Schedule(sched); err != nil {
		return err
	}
	if err := ress.ScheduleHistory(sched); err != nil {
		return err
	}
	if err := upt.Schedule(sched); err != nil {
		return err
	}
	if err := whs.Schedule(sched); err != nil {
		return err
	}
	if err := nodesSvc.Schedule(sched); err != nil {
		return err
	}
	if err := dnsprov.Schedule(sched); err != nil {
		return err
	}
	if err := setts.UseScheduler(ctx, sched); err != nil {
		a.Log.Warn("saved job schedules not all applied", "err", err)
	}
	go sched.Run(ctx)
	// Catch up at once: zones may wait for a DNS server that is there now.
	if _, err := queue.Enqueue(ctx, zones.JobSync, struct{}{}, jobs.EnqueueOptions{
		LockKey: "schedule:" + zones.JobSync, Unique: true, CreatedBy: "startup",
	}); err != nil && !errors.Is(err, jobs.ErrDuplicate) {
		a.Log.Error("queue the DNS sync", "err", err)
	}

	home, err := site.NewService(a.DB, a.Audit, storefront, brand, a.Log)
	if err != nil {
		return err
	}
	home.Offered = free.Domains
	home.Hostname = func(ctx context.Context) string { return hostnameOf(ctx, certs) }
	home.Panel = panelURL
	home.Apply = func(ctx context.Context, tx *sql.Tx, createdBy, accountID string) error {
		_, err := doms.EnqueueSite(ctx, tx, createdBy, accountID)
		return err
	}
	go func() { // the provider's home page, behind Apache (ADR-0247)
		if err := home.ListenAndServe(ctx); err != nil {
			a.Log.Error("home page listener", "err", err)
		}
	}()

	handler := httpapi.New(httpapi.Deps{
		Site: home,
		Auth: a.Auth, Plans: a.Plans, Accounts: accts, Domains: doms, Databases: dbs, Mail: mails, Files: fls, FTP: ftps, Cron: crons, Tools: tools, Git: gits, Apps: apps, Installer: installer, WordPress: wps, Importer: imps, Transfers: trs, WAF: wafs, Redis: rds, Malware: mws, Advisor: advs, Staff: stf, Support: sup, Uptime: upt, Mofh: mofhs, Billing: storefront, Offered: free, Webhooks: whs, Tickets: tks, DNSProviders: dnsprov, DBUpgrade: dbup, PHP: phpv, Plugins: plug, Lists: lsts, DBServers: dbsrv, Nodes: nodesSvc, SSO: ssos, SAML: samls, WebDisk: wds, Calendar: cal, Resources: ress, Team: tms, Search: search.NewService(a.DB), Prefs: prefs.NewService(a.DB), SSH: sshs, Terminal: terms, IPs: ipsvc, Alerts: als, Announcements: announcements.NewService(a.DB, a.Audit), Hooks: hks, Languages: languages.NewService(a.DB, a.Audit), Branding: brand, Skeletons: skels, Stats: sts, Backups: bks, ServerInfo: svi, Settings: setts, Resellers: rss, Messages: msgs, Firewall: fws, Zones: zs, SSL: certs, Jobs: queue, Agent: agent, Audit: a.Audit, Log: a.Log,
		SecureCookies: !a.Cfg.API.InsecureDevHTTP,
		UI:            web.Dist(),
	})
	srv := &http.Server{
		Addr:              a.Cfg.API.Listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(a.Log.Handler(), slog.LevelWarn),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if !a.Cfg.API.InsecureDevHTTP {
		pc := panelCerts{panel: newCertReloader(a.Cfg.API.TLSCert, a.Cfg.API.TLSKey)}
		if pc.panel.current() == nil {
			_, err := tls.LoadX509KeyPair(a.Cfg.API.TLSCert, a.Cfg.API.TLSKey)
			return fmt.Errorf("panel certificate: %w", err)
		}
		hostCert, hostKey := a.Cfg.API.HostCertFiles()
		pc.host = newCertReloader(hostCert, hostKey)
		pc.branded = &brandedCerts{load: certs.PanelHostTLS}
		srv.TLSConfig.GetCertificate = pc.GetCertificate
	}

	if key := strings.TrimSpace(string(frontKey)); key != "" {
		front := &http.Server{
			Addr: config.FrontAddr, Handler: httpapi.Front(key, handler), ReadHeaderTimeout: srv.ReadHeaderTimeout,
			ReadTimeout: srv.ReadTimeout, WriteTimeout: srv.WriteTimeout, IdleTimeout: srv.IdleTimeout, MaxHeaderBytes: srv.MaxHeaderBytes, ErrorLog: srv.ErrorLog,
		}
		srv.Handler = httpapi.WithoutPort(func(ctx context.Context) string { return hostnameOf(ctx, certs) }, handler)
		go func() { // the panel on its own port goes on without it
			if err := front.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				a.Log.Error("listener for the web server in front", "err", err)
			}
		}()
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = front.Shutdown(ctx)
		}()
	}

	go purgeSessions(ctx, a)
	go func() { // mail apps' settings, behind Apache (ADR-0050)
		if err := mails.ServeAutoconfig(ctx); err != nil {
			a.Log.Error("mail autoconfig listener", "err", err)
		}
	}()

	errc := make(chan error, 1)
	go func() {
		a.Log.Info("xcp-api listening", "addr", a.Cfg.API.Listen, "version", version.Version, "tls", !a.Cfg.API.InsecureDevHTTP)
		if a.Cfg.API.InsecureDevHTTP {
			errc <- srv.ListenAndServe()
		} else {
			errc <- srv.ListenAndServeTLS("", "") // certificates from GetCertificate
		}
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
	}
	a.Log.Info("xcp-api shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	stop()       // also stops the worker if the server failed on its own
	<-workerDone // let running jobs finish and record their result
	return err
}

// requireLoopback stops plain-HTTP dev mode from ever listening on a public address.
func requireLoopback(listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("api.insecure_dev_http requires a loopback api.listen address (like 127.0.0.1:2443), got %q", listen)
	}
	return nil
}

func purgeSessions(ctx context.Context, a *app.App) {
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	for {
		if n, err := a.DB.DeleteExpiredSessions(ctx, time.Now()); err != nil && ctx.Err() == nil {
			a.Log.Warn("purge expired sessions", "err", err)
		} else if n > 0 {
			a.Log.Info("purged expired sessions", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// listenPort returns the port of a listen address like ":2443".
func listenPort(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// hostnameOf returns the server's host name for mail addresses and links.
func hostnameOf(ctx context.Context, certs *ssl.Service) string {
	if h := certs.Hostname(ctx); h != "" {
		return h
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "localhost"
}
