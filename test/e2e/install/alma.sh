#!/bin/sh
# End-to-end test of XCP on AlmaLinux 9, stage 1 (ADR-0167): the installer with --no-mail --no-dns --no-ftp, then the websites and databases suites.
# Usage (from the repo root, Docker running; the binaries in .dev/linux, as run.sh builds them):  sh test/e2e/install/alma.sh
set -eu
NAME=xcp-alma-e2e
OUT=.dev/linux
mkdir -p "$OUT"
for b in xcp-agent xcp-api xcpctl xcp-install xcp-userd xcp-ftpauth xcp-cronrun xcp-logd xcp-mailpolicy; do
  [ -x "$OUT/$b" ] || GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$OUT/$b" "./cmd/$b"
done
docker build -q -f test/e2e/install/Dockerfile.alma9 -t xcp-systemd-alma9 test/e2e/install >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --name "$NAME" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock -h panel.test.example xcp-systemd-alma9 >/dev/null
trap 'docker rm -f "$NAME" >/dev/null' EXIT
docker cp "$OUT/." "$NAME:/opt/xcp/"
for f in xcpe2e.py websites.py databases.py; do docker cp "test/e2e/install/$f" "$NAME:/opt/xcp/$f"; done
docker exec "$NAME" sh -c 'chmod +x /opt/xcp/* && until systemctl is-system-running --wait >/dev/null 2>&1 || [ "$(systemctl is-system-running)" = degraded ]; do sleep 1; done'
echo "== a full install is refused: mail, DNS and FTP are not there yet"
if docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example >/tmp/alma-refused.log 2>&1; then echo "FAIL a full install went ahead"; exit 1; fi
grep -q -- "--no-mail --no-dns --no-ftp" /tmp/alma-refused.log && echo "OK   it says which roles to leave out" || { echo "FAIL the refusal: $(tail -2 /tmp/alma-refused.log)"; exit 1; }
echo "== install: web server, PHP and MariaDB"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --no-mail --no-dns --no-ftp >/tmp/alma-install.log 2>&1 || { tail -30 /tmp/alma-install.log; exit 1; }
docker exec "$NAME" sh -c 'systemctl is-active httpd && systemctl is-active php83-php-fpm && systemctl is-active mariadb && systemctl is-active xcp-api' >/dev/null && echo "OK   httpd, PHP-FPM, MariaDB and the panel run" || { echo "FAIL a service is down"; docker exec "$NAME" systemctl --failed --no-pager; exit 1; }
echo "e2e test password 42" | docker exec -i "$NAME" /opt/xcp/xcpctl admin create --username e2etest >/dev/null
echo "== websites (accounts, domains, httpd, PHP-FPM, isolation)"
docker exec "$NAME" python3 /opt/xcp/websites.py
echo "== databases (MariaDB, privileges, phpMyAdmin sign-on)"
docker exec "$NAME" python3 /opt/xcp/databases.py
echo "== re-run"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --no-mail --no-dns --no-ftp >/dev/null && echo "OK   a second run works"
