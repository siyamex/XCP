package install

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/mailpolicy"
	"github.com/siyamex/XCP/internal/osinfo"
)

// Mail files that are not rendered from settings (ADR-0007).
const (
	PostfixMasterCF = agent.PostfixConfDir + "/master.cf"
	DovecotConf     = "/etc/dovecot/dovecot.conf"
	mailMaps        = agent.PostfixConfDir + "/xcp"
	rspamdLocal     = agent.RspamdConfDir + "/local.d"
)

// The maps the agent writes; empty files let Postfix start before any
// account has mail.
var postfixMaps = []string{
	"domains", "alias_domains", "relay_domains", "mailboxes", "aliases", "recipient_access", "sender_logins", "sasl_access",
	"transport",
}

const dovecotConf = `# Managed by XCP (xcp-install; ADR-0007). Changes are overwritten.
protocols = imap pop3 lmtp
listen = *, ::
log_path = syslog
mail_location = maildir:~/Maildir
mail_plugins = $mail_plugins quota
# Mailboxes belong to account users (UID 10000 and up).
first_valid_uid = 10000
first_valid_gid = 10000
auth_mechanisms = plain login
disable_plaintext_auth = yes
auth_cache_size = 10M
auth_cache_ttl = 1 hour
auth_cache_negative_ttl = 1 min

passdb {
  driver = passwd-file
  args = scheme=ARGON2ID username_format=%Lu /etc/dovecot/xcp/passwd
}
# Temporary passwords for webmail sign-on (ADR-0008), tried after the real one.
passdb {
  driver = passwd-file
  args = scheme=SHA256 username_format=%Lu /etc/dovecot/xcp/tokens
}
userdb {
  driver = passwd-file
  args = username_format=%Lu /etc/dovecot/xcp/passwd
}

namespace inbox {
  inbox = yes
  separator = /
  mailbox Drafts {
    special_use = \Drafts
    auto = subscribe
  }
  mailbox Junk {
    special_use = \Junk
    auto = subscribe
  }
  mailbox Sent {
    special_use = \Sent
    auto = subscribe
  }
  mailbox Trash {
    special_use = \Trash
    auto = subscribe
  }
}

service lmtp {
  unix_listener /var/spool/postfix/private/dovecot-lmtp {
    mode = 0600
    user = postfix
    group = postfix
  }
}
service auth {
  unix_listener /var/spool/postfix/private/auth {
    mode = 0660
    user = postfix
    group = postfix
  }
}

plugin {
  quota = count:User quota
  quota_vsizes = yes
  # Autoresponders (ADR-0008), written by xcp-agent; then the user's own filters.
  sieve_before = /etc/dovecot/xcp/sieve/%d/%n.sieve
  sieve = file:~/sieve;active=~/.dovecot.sieve
}
protocol lmtp {
  mail_plugins = $mail_plugins sieve
}
protocol imap {
  mail_plugins = $mail_plugins imap_quota
}

ssl = required
ssl_min_protocol = TLSv1.2
!include /etc/dovecot/xcp/ssl.conf
!include_try /etc/dovecot/xcp/99-xcp-custom.conf
`

// dovecot24Conf is dovecotConf in Dovecot 2.4's language (Debian 13, ADR-0169): the same mail folders, files and sockets.
const dovecot24Conf = `# Managed by XCP (xcp-install; ADR-0007, ADR-0169). Changes are overwritten.
dovecot_config_version = 2.4.0
dovecot_storage_version = 2.4.0
protocols = imap pop3 lmtp
listen = *, ::
log_path = syslog
mail_driver = maildir
mail_path = ~/Maildir
mail_plugins {
  quota = yes
}
# Mailboxes belong to account users (UID 10000 and up).
first_valid_uid = 10000
first_valid_gid = 10000
auth_mechanisms = plain login
auth_allow_cleartext = no
auth_username_format = %{user | lower}
auth_cache_size = 10M
auth_cache_ttl = 1 hour
auth_cache_negative_ttl = 1 min

passdb passwd-file {
  passwd_file_path = /etc/dovecot/xcp/passwd
}
# Temporary passwords for webmail sign-on (ADR-0008), tried after the real one.
passdb tokens {
  driver = passwd-file
  passwd_file_path = /etc/dovecot/xcp/tokens
}
userdb passwd-file {
  passwd_file_path = /etc/dovecot/xcp/passwd
}

namespace inbox {
  inbox = yes
  separator = /
  mailbox Drafts {
    special_use = \Drafts
    auto = subscribe
  }
  mailbox Junk {
    special_use = \Junk
    auto = subscribe
  }
  mailbox Sent {
    special_use = \Sent
    auto = subscribe
  }
  mailbox Trash {
    special_use = \Trash
    auto = subscribe
  }
}

service lmtp {
  unix_listener /var/spool/postfix/private/dovecot-lmtp {
    mode = 0600
    user = postfix
    group = postfix
  }
}
service auth {
  unix_listener /var/spool/postfix/private/auth {
    mode = 0660
    user = postfix
    group = postfix
  }
}

# The limit of a mailbox comes from its line in the passwd file (quota_storage_size).
quota "User quota" {
  quota_driver = count
}
# Autoresponders (ADR-0008), written by xcp-agent; then the user's own filters.
sieve_script before {
  type = before
  path = /etc/dovecot/xcp/sieve/%{user | domain}/%{user | username}.sieve
}
sieve_script personal {
  driver = file
  path = ~/sieve
  active_path = ~/.dovecot.sieve
}
protocol lmtp {
  mail_plugins {
    sieve = yes
  }
}
protocol imap {
  mail_plugins {
    imap_quota = yes
  }
}

ssl = required
ssl_min_protocol = TLSv1.2
!include /etc/dovecot/xcp/ssl.conf
!include_try /etc/dovecot/xcp/99-xcp-custom.conf
`

const rspamdDKIM = `# Managed by XCP (xcp-install; ADR-0007). Changes are overwritten.
# Keys per domain, written by xcp-agent; domains not in the map are not signed.
enabled = true;
path = "` + agent.RspamdDKIMDir + `/$domain.$selector.key";
selector_map = "` + agent.RspamdConfDir + `/xcp/dkim_selectors.map";
allow_username_mismatch = true;
try_fallback = false;
use_esld = false;
sign_authenticated = true;
sign_local = true;
`

// Rspamd's Redis asks for a password: every account on the server can reach the loopback (ADR-0266).
const (
	RedisPasswordFile = SecretsDir + "/redis-password"
	RedisConf         = "/etc/xcp/redis.conf"
	RspamdController  = agent.RspamdConfDir + "/override.d/worker-controller.inc"
)

// redisDropInFile is under the unit's real name: the other one is only an alias of it.
func redisDropInFile(rhel bool) string {
	if rhel {
		return "/etc/systemd/system/redis.service.d/xcp.conf"
	}
	return "/etc/systemd/system/redis-server.service.d/xcp.conf"
}

func rspamdRedis(password string) string {
	return "# Managed by XCP (xcp-install; ADR-0007, ADR-0266). Greylisting and the history keep their state here.\nservers = \"127.0.0.1\";\npassword = \"" + password + "\";\n"
}

func redisConf(password string) string {
	return "# Managed by XCP (xcp-install; ADR-0266). Changes are overwritten.\nrequirepass " + password + "\n"
}

// redisDropIn adds redisConf after the package's own file, which stays as it is so that its updates ask nothing.
const redisDropIn = `# Managed by XCP (xcp-install; ADR-0266). Changes are overwritten.
[Service]
ExecStart=
ExecStart=/usr/bin/redis-server /etc/redis/redis.conf --include /etc/xcp/redis.conf --supervised systemd --daemonize no
`

// rspamdController: a socket only Rspamd and root can open, instead of a port that trusts whoever is on this server. By hand: rspamc -h <socket> stat.
const rspamdController = `# Managed by XCP (xcp-install; ADR-0266). Changes are overwritten.
bind_socket = "/run/rspamd/xcp-controller.sock mode=0600";
`

// mailSettings returns the mail settings the agent last applied, or the
// defaults for a new server.
func (in *installer) mailSettings() (agent.MailSettings, bool, error) {
	s := agent.MailSettings{Hostname: strings.ToLower(in.o.Hostname), MaxMessageMB: 50, RBLs: []string{}, HeloChecks: true}
	b, err := os.ReadFile(in.path(agent.MailSettingsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	var stored agent.MailSettings
	if err := json.Unmarshal(b, &stored); err != nil {
		return s, false, err
	}
	return stored, true, nil
}

func (in *installer) mail(ctx context.Context) error {
	if in.o.NoMail {
		in.logf("    skipped (--no-mail)")
		return nil
	}
	if in.o.DryRun {
		in.logf("    would install postfix, dovecot, rspamd and redis-server, and write their configuration")
		return nil
	}
	installed, err := in.o.Sys.InstallMailServer(ctx)
	if err != nil {
		return err
	}
	if installed {
		in.changed("installed postfix, dovecot, rspamd and redis-server")
	}
	_, dovecotGID, err := in.o.Sys.LookupIDs("dovecot")
	if err != nil {
		return err
	}
	_, rspamdGID, err := in.o.Sys.LookupIDs("_rspamd")
	if err != nil {
		return err
	}
	_, redisGID, err := in.o.Sys.LookupIDs("redis")
	if err != nil {
		return err
	}
	radicaleUID, radicaleGID, err := in.o.Sys.LookupIDs("radicale")
	if err != nil {
		return err
	}
	in.mailGIDs = map[owner]int{rootDovecot: dovecotGID, rootRspamd: rspamdGID, rootRedis: redisGID, svcRadicale: radicaleGID}
	in.radicaleUID = radicaleUID
	if err := in.makeDirs([]dirSpec{
		{path.Dir(agent.MailFragmentDir), 0o700, rootRoot},
		{agent.MailFragmentDir, 0o700, rootRoot},
		{mailpolicy.LimitsDir, 0o750, rootSvc}, // the sending limits for xcp-mailpolicy on a node (ADR-0160)
		{mailMaps, 0o755, rootRoot},
		{agent.DovecotXCPDir, 0o755, rootDovecot},
		{agent.DovecotSieveDir, 0o755, rootRoot},
		{path.Dir(RadicaleConf), 0o755, rootRoot},
		{RadicaleAuthDir, 0o755, rootRoot},
		{RadicaleData, 0o750, radicaleSelf}, // the package leaves it to root; Radicale writes its calendars here
		{path.Dir(RadicaleDropIn), 0o755, rootRoot},
		{rspamdLocal, 0o755, rootRoot},
		{path.Dir(RspamdController), 0o755, rootRoot},
		{path.Dir(redisDropInFile(osinfo.RHEL())), 0o755, rootRoot},
		{agent.RspamdConfDir + "/xcp", 0o755, rootRoot},
		{agent.RspamdDKIMDir, 0o750, rootRspamd},
	}); err != nil {
		return err
	}
	for _, m := range postfixMaps {
		if _, err := in.writeFile(mailMaps+"/"+m, nil, 0o644, rootRoot, true); err != nil {
			return err
		}
	}
	if _, err := in.writeFile(mailMaps+"/relay_password", nil, 0o600, rootRoot, true); err != nil {
		return err
	}
	for _, f := range []string{"passwd", "tokens"} {
		if _, err := in.writeFile(agent.DovecotXCPDir+"/"+f, nil, 0o640, rootDovecot, true); err != nil {
			return err
		}
	}
	if _, err := in.writeFile(agent.RspamdConfDir+"/xcp/dkim_selectors.map", nil, 0o644, rootRoot, true); err != nil {
		return err
	}
	set, ok, err := in.mailSettings()
	if err != nil {
		return err
	}
	if !ok {
		b, _ := json.Marshal(set)
		if _, err := in.writeFile(agent.MailSettingsFile, b, 0o600, rootRoot, false); err != nil {
			return err
		}
	}
	cert, key := CertFile, KeyFile
	if _, err := os.Stat(in.path(HostCertFile)); err == nil {
		cert, key = HostCertFile, HostKeyFile
	}
	mailman, err := in.mailman(ctx)
	if err != nil {
		return err
	}
	mainCF, sslConf, greylist := agent.MailRenderDefaultsWith(set, cert, key, mailman)
	masterCF, err := agent.MailMasterCF(in.path(agent.MailFragmentDir), "/home")
	if err != nil {
		return err
	}
	fresh, err := newSecret()
	if err != nil {
		return err
	}
	if _, err := in.writeFile(RedisPasswordFile, fresh, 0o600, rootRoot, true); err != nil {
		return err
	}
	redisPassword, err := os.ReadFile(in.path(RedisPasswordFile))
	if err != nil {
		return err
	}
	redisPW := strings.TrimSpace(string(redisPassword))
	if len(redisPW) < 32 {
		return errors.New(RedisPasswordFile + " is empty or too short: delete it and run the installer again")
	}
	changed := map[string]bool{}
	for _, f := range []struct {
		path, content, unit string
		mode                os.FileMode
		own                 owner
	}{
		{agent.PostfixConfDir + "/main.cf", mainCF, "postfix.service", 0o644, rootRoot},
		{PostfixMasterCF, masterCF, "postfix.service", 0o644, rootRoot},
		{DovecotConf, dovecotConfig(osinfo.RHEL(), osinfo.NewDovecot()), "dovecot.service", 0o644, rootRoot},
		{agent.DovecotXCPDir + "/ssl.conf", sslConf, "dovecot.service", 0o644, rootRoot},
		{rspamdLocal + "/dkim_signing.conf", rspamdDKIM, "rspamd.service", 0o644, rootRoot},
		{RedisConf, redisConf(redisPW), "redis-server.service", 0o640, rootRedis},
		{redisDropInFile(osinfo.RHEL()), redisDropIn, "redis-server.service", 0o644, rootRoot},
		{rspamdLocal + "/redis.conf", rspamdRedis(redisPW), "rspamd.service", 0o640, rootRspamd},
		{RspamdController, rspamdController, "rspamd.service", 0o644, rootRoot},
		{rspamdLocal + "/greylist.conf", greylist, "rspamd.service", 0o644, rootRoot},
		{rspamdLocal + "/milter_headers.conf", agent.RspamdMilterHeaders, "rspamd.service", 0o644, rootRoot},
		{RadicaleConf, radicaleConf, "radicale.service", 0o644, rootRoot},
		{RadicaleAuthModule, radicaleAuth, "radicale.service", 0o644, rootRoot},
		{RadicaleDropIn, radicaleDropIn, "radicale.service", 0o644, rootRoot},
	} {
		wrote, err := in.writeFile(f.path, []byte(f.content), f.mode, f.own, false)
		if err != nil {
			return err
		}
		changed[f.unit] = changed[f.unit] || wrote || installed
	}
	// The secret that lets the panel, and nobody else, speak for a mailbox to Radicale (kept once made).
	secret, err := newSecret()
	if err != nil {
		return err
	}
	wroteSecret, err := in.writeFile(RadicaleSecret, secret, 0o640, svcRadicale, true)
	if err != nil {
		return err
	}
	changed["radicale.service"] = changed["radicale.service"] || wroteSecret
	if changed["radicale.service"] || changed["redis-server.service"] {
		if err := in.o.Sys.Systemctl(ctx, "daemon-reload"); err != nil { // the drop-ins
			return err
		}
	}
	if err := in.o.Sys.Systemctl(ctx, "enable", "--now", "redis-server.service", "rspamd.service", "dovecot.service", "xcp-mailpolicy.service", "postfix.service", "radicale.service"); err != nil {
		return err
	}
	// in.restart: the binaries changed, xcp-mailpolicy among them; the
	// running daemon would keep the old code until the server restarts.
	changed["xcp-mailpolicy.service"] = in.restart
	for _, unit := range []string{"redis-server.service", "rspamd.service", "dovecot.service", "xcp-mailpolicy.service", "postfix.service", "radicale.service"} {
		if changed[unit] {
			if err := in.o.Sys.Systemctl(ctx, "restart", unit); err != nil {
				return err
			}
		}
	}
	if in.o.NoWeb {
		in.logf("    webmail skipped: it needs the web server (--no-web)")
		return nil
	}
	return in.webmail(ctx, set.MaxMessageMB)
}

// rhelPassdbs replaces the two passwd-file password databases on RHEL 9, whose Dovecot is built without libsodium and so cannot check Argon2id
// (ADR-0168): xcp-mailauth checks the same files as Dovecot's checkpassword program. The user database stays passwd-file.
const rhelPassdbs = `passdb {
  driver = checkpassword
  args = ` + "/usr/sbin/xcp-mailauth" + `
}
`

// dovecotConfig is Dovecot's configuration for this system: RHEL 9's Dovecot is 2.3 without Argon2, Debian 13's is 2.4.
func dovecotConfig(rhel, v24 bool) string {
	if v24 {
		return dovecot24Conf
	}
	if !rhel {
		return dovecotConf
	}
	// The auth process's 256 MB address-space limit passes to xcp-mailauth, and the Go runtime reserves more at start.
	conf := strings.Replace(dovecotConf, "service auth {\n", "service auth {\n  vsz_limit = 0\n", 1)
	start := strings.Index(conf, "passdb {")
	end := strings.Index(conf, "userdb {")
	return conf[:start] + rhelPassdbs + conf[end:]
}
