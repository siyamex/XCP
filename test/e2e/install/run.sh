#!/bin/sh
# End-to-end installer test in an Ubuntu 24.04 container with systemd.
# Usage (from the repo root, Docker running):  sh test/e2e/install/run.sh
set -eu
NAME=xcp-install-e2e
OUT=.dev/linux
mkdir -p "$OUT"
for b in xcp-agent xcp-api xcpctl xcp-install xcp-userd xcp-ftpauth xcp-cronrun xcp-logd xcp-mailpolicy xcp-mailauth; do
  GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$OUT/$b" "./cmd/$b"
done
# Pebble, Let's Encrypt's test CA, for acme.py: a pinned version, built from source.
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go install github.com/letsencrypt/pebble/v2/cmd/pebble@v2.10.1
gobin=$(go env GOBIN); [ -n "$gobin" ] || gobin="$(go env GOPATH)/bin"
cp "$gobin/linux_amd64/pebble" "$OUT/pebble" 2>/dev/null || cp "$gobin/pebble" "$OUT/pebble"
# XCP_E2E_OS=debian12 or debian13 runs the same steps on Debian 12 (ADR-0157) or 13 (ADR-0169); the default is Ubuntu 24.04.
DF=Dockerfile; case "${XCP_E2E_OS:-}" in debian12|debian13) DF=Dockerfile.$XCP_E2E_OS ;; esac
IMG="xcp-systemd${XCP_E2E_OS:+-$XCP_E2E_OS}"
docker build -q -f "test/e2e/install/$DF" -t "$IMG" test/e2e/install >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --sysctl net.ipv4.ip_unprivileged_port_start=1024 --name "$NAME" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
  --tmpfs /run --tmpfs /run/lock -h panel.test.example "$IMG" >/dev/null
LOG=$(mktemp)
trap 'docker rm -f "$NAME" >/dev/null; rm -f "$LOG" "$LOG.rc" "$LOG.failed"' EXIT

# step TITLE CMD...: runs CMD, showing its output. When it fails, its
# failure lines become GitHub annotations, which can be read without the
# job's log; outside GitHub they are just more lines.
step() {
  title=$1
  shift
  echo "== $title"
  { rc=0; "$@" 2>&1 || rc=$?; echo "$rc" >"$LOG.rc"; } | tee "$LOG"
  rc=$(cat "$LOG.rc")
  [ "$rc" = 0 ] && return 0
  title=$(echo "$title" | sed 's/,/%2C/g; s/:/%3A/g') # property syntax of workflow commands
  { grep -E '^(FAIL|Traceback)|Error|error' "$LOG" || true; tail -n 3 "$LOG"; } | tail -n 8 | while IFS= read -r line; do
    echo "::error title=e2e $title::$line"
  done
  docker exec "$NAME" journalctl -p warning -n 5 --no-pager -o cat 2>/dev/null | while IFS= read -r line; do
    echo "::error title=e2e $title (journal)::$line"
  done
  # XCP_E2E_KEEP_GOING=1 (a long run on a developer machine): note the failure and go on, so one flaky step does not hide what comes after it; CI stops at the first.
  if [ -n "${XCP_E2E_KEEP_GOING:-}" ]; then echo "$title" >>"$LOG.failed"; return 0; fi
  exit "$rc"
}

docker cp "$OUT/." "$NAME:/opt/xcp/"
docker exec "$NAME" sh -c 'chmod +x /opt/xcp/* && until systemctl is-system-running --wait >/dev/null 2>&1 || [ "$(systemctl is-system-running)" = degraded ]; do sleep 1; done'
step "install" docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example
step "doctor" docker exec "$NAME" xcpctl doctor
for f in xcpe2e.py websites.py dns.py certificates.py databases.py mail.py files.py ftp.py cron.py ssh.py terminal.py ips.py alerts.py announcements.py branding.py emailtemplates.py passkeys.py visitors.py mailclients.py apiaudit.py signin.py usage.py move.py skeleton.py phpini.py userdir.py hostnet.py rootaccess.py mailfilters.py bkparts.py sysbackup.py ftpdest.py stats.py backups.py remotebackups.py serverinfo.py firewall.py isolation.py phpisolation.py websettings.py mailqueue.py spam.py sendlimits.py mailabuse.py messages.py notices.py resellers.py securitysettings.py acme.py acceptance.py languages.py profiles.py hooks.py staff.py overrides.py ownbackups.py incremental.py rename.py convertdomain.py cronjail.py resources.py resellerlists.py resellerips.py sharedip.py dnstemplate.py brandinglinks.py packagetransfer.py bulk.py mailstats.py mailtrace.py mailperms.py mailsecurity.py dbprocesses.py mariadbsettings.py userdirectives.py preview.py envvars.py webtypes.py includes.py maintenance.py support.py demo.py uptime.py mofh.py webhooks.py tickets.py dnsprovider.py dnscluster.py sso.py webdisk.py caldav.py whmcs.py fossbilling.py appcatalog.py billing.py helplinks.py dbupgrade.py plugins.py lists.py dbservers.py homepage.py phpversions.py; do docker cp "test/e2e/install/$f" "$NAME:/opt/xcp/$f"; done
echo "e2e test password 42" | docker exec -i "$NAME" xcpctl admin create --username e2etest
step "websites (accounts, domains, Apache, PHP-FPM, isolation)" docker exec "$NAME" python3 /opt/xcp/websites.py
step "DNS (PowerDNS zones, records)" docker exec "$NAME" python3 /opt/xcp/dns.py
step "SSL (uploaded certificate, HTTPS, force HTTPS, AutoSSL reasons)" docker exec "$NAME" python3 /opt/xcp/certificates.py
step "databases (MariaDB, privileges, phpMyAdmin sign-on)" docker exec "$NAME" python3 /opt/xcp/databases.py
step "mail (Postfix, Dovecot, Rspamd: delivery, forwarders, submission, DKIM)" docker exec "$NAME" python3 /opt/xcp/mail.py
step "files (file manager as the account user)" docker exec "$NAME" python3 /opt/xcp/files.py
step "FTP (Pure-FTPd, xcp-ftpauth: chroot, quota, FTPS, suspension)" docker exec "$NAME" python3 /opt/xcp/ftp.py
step "cron (jobs as the account user in its slice: last run, mail, no overlap, suspension)" docker exec "$NAME" python3 /opt/xcp/cron.py
step "SSH keys (authorized_keys of the account, suspension, no shell, links refused)" docker exec "$NAME" python3 /opt/xcp/ssh.py
step "usage and logs (xcp-logd: web, FTP and mail bytes once per domain; log viewers)" docker exec "$NAME" python3 /opt/xcp/stats.py
step "backups (full account archive: files, database, settings; download; root-only)" docker exec "$NAME" python3 /opt/xcp/backups.py
step "remote backup destinations (copy, compare, lose the local one, fetch it back, restore)" docker exec "$NAME" python3 /opt/xcp/remotebackups.py
step "admin server pages (dashboard, services, job monitor, sessions, sign-in history)" docker exec "$NAME" python3 /opt/xcp/serverinfo.py
step "security settings (password rules, SSH guard, validation)" docker exec "$NAME" python3 /opt/xcp/securitysettings.py
step "spam filters (per mailbox: threshold, Junk or delete, allow and block lists; Rspamd header)" docker exec "$NAME" python3 /opt/xcp/spam.py
step "isolation (accounts and .htaccess proxies cannot reach Redis, Rspamd and other internal services; mail is still filtered)" docker exec "$NAME" python3 /opt/xcp/isolation.py
step "PHP isolation (a .htaccess cannot use the PHP of another account or of the web server)" docker exec "$NAME" python3 /opt/xcp/phpisolation.py
step "mail sending limits (xcp-mailpolicy: per account and hour, 450 when used up)" docker exec "$NAME" python3 /opt/xcp/sendlimits.py
step "mail of the accounts' programs (PHP mail() and port 25: the limit, no sending as another customer)" docker exec "$NAME" python3 /opt/xcp/mailabuse.py
step "messages (welcome message of new accounts and a message to all customers, through Postfix)" docker exec "$NAME" python3 /opt/xcp/messages.py
step "notices (suspension and reactivation mail, editable texts, master switch)" docker exec "$NAME" python3 /opt/xcp/notices.py
step "resellers (limits, own packages and accounts, isolation, quota)" docker exec "$NAME" python3 /opt/xcp/resellers.py
step "web terminal (login shell over a WebSocket as the account, resize, jail, limits, hang-up, suspension)" docker exec "$NAME" python3 /opt/xcp/terminal.py
step "IP addresses (extra address on a dummy interface, dedicated to an account: vhosts, DNS, back to shared)" docker exec "$NAME" python3 /opt/xcp/ips.py
step "admin alerts (contacts, test message, a stopped service opens and resolves a mailed alert)" docker exec "$NAME" python3 /opt/xcp/alerts.py
step "announcements (admin and reseller to their audiences, schedule, hide, only the writer changes)" docker exec "$NAME" python3 /opt/xcp/announcements.py
step "branding (admin and reseller name, colour, logo, footer, login message; images checked)" docker exec "$NAME" python3 /opt/xcp/branding.py
step "email templates (preview, test mail, certificate notice with the brand)" docker exec "$NAME" python3 /opt/xcp/emailtemplates.py
step "passkeys (software authenticator: add, passwordless, second factor, refusals, IP address)" docker exec "$NAME" python3 /opt/xcp/passkeys.py
step "visitor statistics (GoAccess report of one domain, sandboxed, own account only)" docker exec "$NAME" python3 /opt/xcp/visitors.py
step "mail client setup (Thunderbird and Outlook lookups through Apache, Apple profile)" docker exec "$NAME" python3 /opt/xcp/mailclients.py
step "API description and audit log (filters, paging, chain, admins only)" docker exec "$NAME" python3 /opt/xcp/apiaudit.py
step "Sign-in tools for resellers (2FA reset, forced password change)" docker exec "$NAME" python3 /opt/xcp/signin.py
step "Over-quota and over-bandwidth lists (resellers and admins)" docker exec "$NAME" python3 /opt/xcp/usage.py
step "Moving accounts between owners (single and bulk, limits)" docker exec "$NAME" python3 /opt/xcp/move.py
step "Skeleton of new accounts (admin and reseller)" docker exec "$NAME" python3 /opt/xcp/skeleton.py
step "PHP settings per version (server-wide, domain wins)" docker exec "$NAME" python3 /opt/xcp/phpini.py
step "~user URLs (static only, server name only)" docker exec "$NAME" python3 /opt/xcp/userdir.py
step "DNS resolvers and network time" docker exec "$NAME" python3 /opt/xcp/hostnet.py
step "Root SSH keys and password" docker exec "$NAME" python3 /opt/xcp/rootaccess.py
step "Mail filters (rules and Sieve)" docker exec "$NAME" python3 /opt/xcp/mailfilters.py
step "Partial backups and single-file restore" docker exec "$NAME" python3 /opt/xcp/bkparts.py
step "System backups and the backup report" docker exec "$NAME" python3 /opt/xcp/sysbackup.py
step "FTP backup destination through rclone" docker exec "$NAME" python3 /opt/xcp/ftpdest.py
step "mail queue (list, try again, delete; admins only)" docker exec "$NAME" python3 /opt/xcp/mailqueue.py
step "web settings (error pages, hotlink protection, IP blocker, compression, caching)" docker exec "$NAME" python3 /opt/xcp/websettings.py
step "firewall (nftables rules in the kernel, bans, restrictions, closed policy that keeps the panel open, off again)" docker exec "$NAME" python3 /opt/xcp/firewall.py
step "ACME (AutoSSL issuing through Pebble, HTTP-01 via PowerDNS and Apache)" docker exec "$NAME" python3 /opt/xcp/acme.py
# phpext.py is not run here: it hung in this container (the same steps pass on a VM); see STATUS.
step "Language manager (add, translate, switch on, export and import)" docker exec "$NAME" python3 /opt/xcp/languages.py
step "Server profiles of the installer (dry runs)" docker exec "$NAME" python3 /opt/xcp/profiles.py
step "Hooks and pre-hooks (refusal with a reason, post-hook, untrusted programs, time limit)" docker exec "$NAME" python3 /opt/xcp/hooks.py
step "Staff logins with limited areas" docker exec "$NAME" python3 /opt/xcp/staff.py
step "Config overrides (SSH, Dovecot, PHP: check, rollback)" docker exec "$NAME" python3 /opt/xcp/overrides.py
step "Own backup destinations and schedules (resellers and customers)" docker exec "$NAME" python3 /opt/xcp/ownbackups.py
step "Incremental backups (chain, browse, restore, download)" docker exec "$NAME" python3 /opt/xcp/incremental.py
step "Rename an account's username" docker exec "$NAME" python3 /opt/xcp/rename.py
step "Convert an addon domain into an account" docker exec "$NAME" python3 /opt/xcp/convertdomain.py
step "Cron jobs of a jailed account" docker exec "$NAME" python3 /opt/xcp/cronjail.py
step "Resource usage per account" docker exec "$NAME" python3 /opt/xcp/resources.py
step "Reseller feature lists" docker exec "$NAME" python3 /opt/xcp/resellerlists.py
step "Reseller IP addresses" docker exec "$NAME" python3 /opt/xcp/resellerips.py
step "Shared address of a reseller" docker exec "$NAME" python3 /opt/xcp/sharedip.py
step "DNS template of a reseller" docker exec "$NAME" python3 /opt/xcp/dnstemplate.py
step "Menu links in branding" docker exec "$NAME" python3 /opt/xcp/brandinglinks.py
step "Package export and import" docker exec "$NAME" python3 /opt/xcp/packagetransfer.py
step "Bulk account actions" docker exec "$NAME" python3 /opt/xcp/bulk.py
step "Mail statistics" docker exec "$NAME" python3 /opt/xcp/mailstats.py
step "Mail trace" docker exec "$NAME" python3 /opt/xcp/mailtrace.py
step "Mailbox permission repair" docker exec "$NAME" python3 /opt/xcp/mailperms.py
step "Mail security settings" docker exec "$NAME" python3 /opt/xcp/mailsecurity.py
step "MariaDB processes and slow log" docker exec "$NAME" python3 /opt/xcp/dbprocesses.py
step "MariaDB settings" docker exec "$NAME" python3 /opt/xcp/mariadbsettings.py
step "A customer's own web directives" docker exec "$NAME" python3 /opt/xcp/userdirectives.py
step "Preview names of sites" docker exec "$NAME" python3 /opt/xcp/preview.py
step "Environment variables of a site" docker exec "$NAME" python3 /opt/xcp/envvars.py
step "Content types and handlers" docker exec "$NAME" python3 /opt/xcp/webtypes.py
step "Apache include editor" docker exec "$NAME" python3 /opt/xcp/includes.py
step "Maintenance mode of a site" docker exec "$NAME" python3 /opt/xcp/maintenance.py
step "Temporary support access (one-time link, areas, revoke, expiry)" docker exec "$NAME" python3 /opt/xcp/support.py
step "Demo mode (read-only account, tokens, terminal, impersonation)" docker exec "$NAME" python3 /opt/xcp/demo.py
step "Uptime checks (up, down after two looks, mail, recovery, loopback refused, pause)" docker exec "$NAME" python3 /opt/xcp/uptime.py
step "MyOwnFreeHost connection (sealed login, test states, access, input checks)" docker exec "$NAME" python3 /opt/xcp/mofh.py
step "Reseller webhooks (secret once, owners apart, events queued, inner addresses refused)" docker exec "$NAME" python3 /opt/xcp/webhooks.py
step "Support tickets (customer, reseller, admin, notes, escalation, mail)" docker exec "$NAME" python3 /opt/xcp/tickets.py
step "External DNS providers (sealed token, test states, zone assignment, access)" docker exec "$NAME" python3 /opt/xcp/dnsprovider.py
step "DNS cluster (secondaries make zones Master with notify and transfer metadata, NS name, status)" docker exec "$NAME" python3 /opt/xcp/dnscluster.py
step "Single sign-on of admins (OIDC round trip, refusals, audit)" docker exec "$NAME" python3 /opt/xcp/sso.py
step "Web Disk (WebDAV logins, confinement, trash, read-only, lockout)" docker exec "$NAME" python3 /opt/xcp/webdisk.py
mailing_lists() {
  docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --mailing-lists >/dev/null && docker exec "$NAME" python3 /opt/xcp/lists.py
}
step "Mailing lists (Mailman installed on top, Postfix hands list mail to it, Dovecot delivers)" mailing_lists
step "Plugins (bundle checks, sandboxed token pages, update rules, uninstall)" docker exec "$NAME" python3 /opt/xcp/plugins.py
step "External MariaDB servers (a second MariaDB over TLS: profiles, accounts, backups, isolation)" docker exec "$NAME" python3 /opt/xcp/dbservers.py
step "MariaDB upgrade wizard (plan, confirmation, checked root-only dump, mariadb-upgrade, kept dumps)" docker exec "$NAME" python3 /opt/xcp/dbupgrade.py
step "Home page of the provider (published on the server name and on a hosted domain)" docker exec "$NAME" python3 /opt/xcp/homepage.py
if [ -n "${XCP_E2E_PHP_REPO:-}" ]; then step "PHP versions (install, sites on both, remove; downloads from packages.sury.org)" docker exec "$NAME" python3 /opt/xcp/phpversions.py; fi
step "Help links of the pages (help address in the branding, refusals)" docker exec "$NAME" python3 /opt/xcp/helplinks.py
step "Calendars and contacts (Radicale behind the panel: CalDAV, CardDAV, secret, purge)" docker exec "$NAME" python3 /opt/xcp/caldav.py
docker exec "$NAME" sh -c 'command -v php >/dev/null || (apt-get install -y php-cli php-curl >/dev/null 2>&1)' || true
docker exec "$NAME" sh -c 'DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends php-curl >/dev/null' || true
docker exec "$NAME" mkdir -p /opt/xcp/whmcs && docker cp integrations/whmcs/modules/servers/xcp/xcp.php "$NAME:/opt/xcp/whmcs/xcp.php"
step "WHMCS server module (connection test, create, password, package, suspend, terminate)" docker exec "$NAME" python3 /opt/xcp/whmcs.py
docker exec "$NAME" mkdir -p /opt/xcp/fossbilling && docker cp integrations/fossbilling/library/Server/Manager/Xcp.php "$NAME:/opt/xcp/fossbilling/Xcp.php"
step "FOSSBilling server manager (connection test, create, password, package, suspend, terminate)" docker exec "$NAME" python3 /opt/xcp/fossbilling.py
step "Storefront (packages on sale, order, Stripe Checkout against a fake Stripe, signed webhook, one account per payment, sign-in)" docker exec "$NAME" python3 /opt/xcp/billing.py
if [ -n "${XCP_E2E_CATALOG:-}" ]; then step "App catalogue (phpMyAdmin, MediaWiki, Joomla, Roundcube: install, fetch, uninstall; downloads from the vendors)" docker exec -e XCP_E2E_APPS="${XCP_E2E_APPS:-}" "$NAME" python3 /opt/xcp/appcatalog.py; fi
step "P1 acceptance (account, domain, DNS, AutoSSL, FTP site, database, HTTPS, mail with DKIM, backup, terminate, restore)" docker exec "$NAME" python3 /opt/xcp/acceptance.py
echo "== re-run";  docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example | grep -E "changed|no admin|installed"
if [ -s "$LOG.failed" ]; then echo "== steps that failed"; cat "$LOG.failed"; exit 1; fi
