#!/bin/sh
# End-to-end test of the BIND driver in an Ubuntu 24.04 container with systemd (a server installed with --dns-driver bind).
# Usage (from the repo root, Docker running; the binaries in .dev/linux, as run.sh builds them):  sh test/e2e/install/bind.sh
set -eu
NAME=xcp-bind-e2e
OUT=.dev/linux
mkdir -p "$OUT"
for b in xcp-agent xcp-api xcpctl xcp-install xcp-userd xcp-ftpauth xcp-cronrun xcp-logd xcp-mailpolicy xcp-mailauth; do
  [ -x "$OUT/$b" ] || GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$OUT/$b" "./cmd/$b"
done
docker build -q -t xcp-systemd test/e2e/install >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true
docker run -d --sysctl net.ipv4.ip_unprivileged_port_start=1024 --name "$NAME" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
  --tmpfs /run --tmpfs /run/lock -h panel.test.example xcp-systemd >/dev/null
trap 'docker rm -f "$NAME" >/dev/null' EXIT
docker cp "$OUT/." "$NAME:/opt/xcp/"
docker exec "$NAME" sh -c 'chmod +x /opt/xcp/* && until systemctl is-system-running --wait >/dev/null 2>&1 || [ "$(systemctl is-system-running)" = degraded ]; do sleep 1; done'
echo "== install (BIND)"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --dns-driver bind --no-mail --no-ftp
for f in xcpe2e.py bind.py; do docker cp "test/e2e/install/$f" "$NAME:/opt/xcp/$f"; done
echo "e2e test password 42" | docker exec -i "$NAME" /opt/xcp/xcpctl admin create --username e2etest >/dev/null
echo "== BIND driver (zones as files, checks, reloads, secondaries, removal)"
docker exec "$NAME" python3 /opt/xcp/bind.py
echo "== re-run (BIND stays, nothing restarts)"
docker exec "$NAME" /opt/xcp/xcp-install --hostname panel.test.example --no-mail --no-ftp | grep -E "changed|installed" || true
docker exec "$NAME" python3 /opt/xcp/bind.py | tail -1
