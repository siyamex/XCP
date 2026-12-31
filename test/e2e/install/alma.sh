#!/bin/sh
# End-to-end test of XCP on AlmaLinux 9 (ADR-0167, ADR-0168): a full install (web, PHP, MariaDB, mail, PowerDNS, FTP), then the suites for each.
# Usage (from the repo root, Docker running; the binaries in .dev/linux, as run.sh builds them):  sh test/e2e/install/alma.sh
set -eu
NAME=xcp-alma-e2e
OUT=.dev/linux
mkdir -p "$OUT"
for b in xcp-agent xcp-api xcpctl xcp-install xcp-userd xcp-ftpauth xcp-cronrun xcp-logd xcp-mailpolicy xcp-mailauth; do
  [ -x "$OUT/$b" ] || GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$OUT/$b" "./cmd/$b"
done
docker build -q -f test/e2e/install/Dockerfile.alma9 -t xcp-systemd-alma9 test/e2e/install >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --sysctl net.ipv4.ip_unprivileged_port_start=1024 --name "$NAME" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock -h panel.test.example xcp-systemd-alma9 >/dev/null
trap 'docker rm -f "$NAME" >/dev/null' EXIT
docker cp "$OUT/." "$NAME:/opt/xcp/"
for f in xcpe2e.py websites.py databases.py dns.py mail.py ftp.py caldav.py; do docker cp "test/e2e/install/$f" "$NAME:/opt/xcp/$f"; done
docker exec "$NAME" sh -c 'chmod +x /opt/xcp/* && until systemctl is-system-running --wait >/dev/null 2>&1 || [ "$(systemctl is-system-running)" = degraded ]; do sleep 1; done'
echo "== mailing lists are refused: Mailman is not packaged there"
if docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --mailing-lists >/tmp/alma-refused.log 2>&1; then echo "FAIL an install with lists went ahead"; exit 1; fi
grep -q -- "leave out --mailing-lists" /tmp/alma-refused.log && echo "OK   it says what to leave out" || { echo "FAIL the refusal: $(tail -2 /tmp/alma-refused.log)"; exit 1; }
echo "== install: web server, PHP, MariaDB, mail, DNS and FTP"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example >/tmp/alma-install.log 2>&1 || { tail -30 /tmp/alma-install.log; exit 1; }
for u in httpd php83-php-fpm mariadb xcp-api postfix dovecot rspamd redis radicale pdns xcp-ftpauth xcp-mailpolicy; do
  docker exec "$NAME" systemctl is-active -q "$u" && echo "OK   $u runs" || { echo "FAIL $u is down"; docker exec "$NAME" systemctl status "$u" --no-pager | tail -15; exit 1; }
done
echo "e2e test password 42" | docker exec -i "$NAME" /opt/xcp/xcpctl admin create --username e2etest >/dev/null
echo "== websites (accounts, domains, httpd, PHP-FPM, isolation)"
docker exec "$NAME" python3 /opt/xcp/websites.py
echo "== DNS (PowerDNS zones, records)"
docker exec "$NAME" python3 /opt/xcp/dns.py
echo "== databases (MariaDB, privileges, phpMyAdmin sign-on)"
docker exec "$NAME" python3 /opt/xcp/databases.py
echo "== mail (Postfix 3.5, Dovecot through xcp-mailauth, Rspamd: delivery, forwarders, submission, DKIM)"
docker exec "$NAME" python3 /opt/xcp/mail.py
echo "== FTP (Pure-FTPd, xcp-ftpauth)"
docker exec "$NAME" python3 /opt/xcp/ftp.py
echo "== calendars and contacts (Radicale)"
docker exec "$NAME" python3 /opt/xcp/caldav.py
echo "== re-run"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example >/dev/null && echo "OK   a second run works"
