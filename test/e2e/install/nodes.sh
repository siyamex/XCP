#!/bin/sh
# End-to-end test of nodes (multi-node, stage 1, ADR-0119) with two containers on Docker's network: a controller (the whole panel) and a node
# (xcp-install --node). Usage (from the repo root, Docker running; the binaries in .dev/linux, as run.sh builds them):  sh test/e2e/install/nodes.sh
set -eu
CTL=xcp-nodes-ctl
NODE=xcp-nodes-node
OUT=.dev/linux
mkdir -p "$OUT"
for b in xcp-agent xcp-api xcpctl xcp-install xcp-userd xcp-ftpauth xcp-cronrun xcp-logd xcp-mailpolicy xcp-mailauth; do
  [ -x "$OUT/$b" ] || GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o "$OUT/$b" "./cmd/$b"
done
docker build -q -t xcp-systemd test/e2e/install >/dev/null
for c in $CTL $NODE; do docker rm -f "$c" >/dev/null 2>&1 || true; done
trap 'docker rm -f $CTL $NODE >/dev/null 2>&1' EXIT
start() {
  docker run -d --sysctl net.ipv4.ip_unprivileged_port_start=1024 --name "$1" --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock -h "$2" xcp-systemd >/dev/null
  docker cp "$OUT/." "$1:/opt/xcp/"
  docker exec "$1" sh -c 'chmod +x /opt/xcp/* && until systemctl is-system-running --wait >/dev/null 2>&1 || [ "$(systemctl is-system-running)" = degraded ]; do sleep 1; done'
}
start $CTL panel.test.example
start $NODE node1.test.example
for f in xcpe2e.py nodes.py; do docker cp "test/e2e/install/$f" "$CTL:/opt/xcp/$f"; done
NODEIP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $NODE)
echo "== the controller: install (no DNS skipped), admin"
docker exec $CTL /opt/xcp/xcp-install --hostname panel.test.example --no-mail --no-ftp >/tmp/nodes-ctl-install.log 2>&1 || { tail -20 /tmp/nodes-ctl-install.log; exit 1; }
echo "e2e test password 42" | docker exec -i $CTL /opt/xcp/xcpctl admin create --username e2etest >/dev/null
echo "== add the node ($NODEIP)"
docker exec $CTL python3 /opt/xcp/nodes.py add "$NODEIP"
docker cp $CTL:/tmp/node-bundle.json /tmp/xcp-node-bundle.json
docker cp /tmp/xcp-node-bundle.json $NODE:/tmp/node-bundle.json
rm -f /tmp/xcp-node-bundle.json
echo "== the node: install --node"
docker exec $NODE /opt/xcp/xcp-install --hostname node1.test.example --node --node-bundle /tmp/node-bundle.json --no-ftp --mailing-lists >/tmp/nodes-node-install.log 2>&1 || { tail -20 /tmp/nodes-node-install.log; exit 1; }
docker exec $NODE sh -c 'systemctl is-active xcp-agent && ! systemctl is-active xcp-api && ss -ltn | grep -q ":2444 "' || { echo "FAIL the node's agent listens and the panel is not running there"; exit 1; }
echo "OK   the node runs the agent on 2444 and no panel"

echo "== the wire: nothing but the panel's certificate gets in"
if printf 'GET / HTTP/1.0\r\n\r\n' | timeout 5 docker exec -i $CTL sh -c "exec 3<>/dev/tcp/$NODEIP/2444; cat >&3; timeout 3 cat <&3" 2>/dev/null | grep -q "HTTP/"; then echo "FAIL plain TCP got an answer"; exit 1; fi
echo "OK   plain TCP gets no answer"
out=$(docker exec $CTL sh -c "(sleep 2) | openssl s_client -connect $NODEIP:2444 -tls1_3 2>&1" || true)
if echo "$out" | grep -qiE "certificate required|alert|tlsv13 alert|error"; then echo "OK   TLS without a client certificate is refused"; else echo "FAIL TLS without a client certificate: $out" | tail -5; exit 1; fi

echo "== the account on the node"
docker exec $CTL python3 /opt/xcp/nodes.py account "$NODEIP"
docker exec $NODE sh -c 'id nd1 >/dev/null && test -d /home/nd1' && echo "OK   the account's user and home are on the node" || { echo "FAIL the account is not on the node"; exit 1; }
docker exec $NODE sh -c 'systemctl is-active xcp-mailpolicy >/dev/null && grep -q "box1@nd1.xcp.test" /var/lib/xcp/mail-limits/nd1.json && grep -q "\"per_hour\":200" /var/lib/xcp/mail-limits/nd1.json' && echo "OK   the node knows the mailbox's sending limit and enforces it (ADR-0160)" || { echo "FAIL no sending limit on the node"; docker exec $NODE sh -c "systemctl status xcp-mailpolicy --no-pager | tail -5; cat /var/lib/xcp/mail-limits/nd1.json"; exit 1; }
docker exec $NODE sh -c 'ls /etc/apache2/xcp/ | grep -q . && grep -rl "nd1.xcp.test" /etc/apache2/ >/dev/null' && echo "OK   its website is configured on the node" || { echo "FAIL no vhost on the node"; exit 1; }
docker exec $CTL sh -c 'grep -rl "nd1.xcp.test" /etc/apache2/ 2>/dev/null | grep -q .' && { echo "FAIL its website is configured here too"; exit 1; } || echo "OK   and not on the controller"
docker exec $NODE sh -c 'mkdir -p /home/nd1/public_html && echo node-e2e-marker > /home/nd1/public_html/index.html && chown -R nd1: /home/nd1/public_html && chmod 755 /home/nd1 /home/nd1/public_html'
sleep 2
body=$(docker exec $CTL curl -s -m 10 -H "Host: nd1.xcp.test" "http://$NODEIP/" || true)
if echo "$body" | grep -q node-e2e-marker; then echo "OK   the node serves the site"; else echo "FAIL the node's site: $body" | head -3; exit 1; fi
here=$(docker exec $CTL curl -s -m 10 -H "Host: nd1.xcp.test" "http://127.0.0.1/" || true)
if echo "$here" | grep -q node-e2e-marker; then echo "FAIL the controller serves it too"; exit 1; else echo "OK   the controller does not"; fi

echo "== the node stopped"
docker stop $NODE >/dev/null
docker exec $CTL python3 /opt/xcp/nodes.py down "$NODEIP"
docker start $NODE >/dev/null
sleep 12
docker exec $NODE sh -c 'until systemctl is-active xcp-agent >/dev/null 2>&1; do sleep 1; done'
docker exec $CTL python3 /opt/xcp/nodes.py up "$NODEIP"

echo "== an account moved to the node and back (ADR-0120)"
docker exec $CTL python3 /opt/xcp/nodes.py move "$NODEIP"
docker exec $NODE sh -c 'id lc1 >/dev/null && grep -q moved-file-marker /home/lc1/public_html/index.html' && echo "OK   the moved account's user and file are on the node" || { echo "FAIL the moved account is not on the node"; exit 1; }
row=$(docker exec $NODE mariadb -N -B -e "SELECT v FROM lc1_mv.t")
[ "$row" = moved-row-marker ] && echo "OK   its database and the row in it are on the node" || { echo "FAIL the database row on the node: $row"; exit 1; }
BK=$(docker exec $CTL cat /tmp/moved-backup-name)
docker exec $NODE test -f "/var/backups/xcp/lc1/$BK" && echo "OK   its older backup is on the node" || { echo "FAIL the backup is not on the node"; exit 1; }
sleep 2
body=$(docker exec $CTL curl -s -m 10 -H "Host: lc1.xcp.test" "http://$NODEIP/" || true)
echo "$body" | grep -q moved-file-marker && echo "OK   the node serves the moved site" || { echo "FAIL the moved site on the node: $body" | head -3; exit 1; }
here=$(docker exec $CTL curl -s -m 10 -H "Host: lc1.xcp.test" "http://127.0.0.1/" || true)
echo "$here" | grep -q moved-file-marker && { echo "FAIL the controller still serves it"; exit 1; } || echo "OK   the controller no longer does"
docker exec $CTL python3 /opt/xcp/nodes.py moveback "$NODEIP"
n=$(docker exec $NODE mariadb -N -B -e "SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = 'lc1_mv'")
docker exec $NODE sh -c '! id lc1 >/dev/null 2>&1 && ! test -d /home/lc1 && ! test -d /var/backups/xcp/lc1' && [ "$n" = 0 ] && echo "OK   the node let go of the account, its database and backups" || { echo "FAIL the node still holds it ($n)"; exit 1; }

echo "== finish"
docker exec $CTL python3 /opt/xcp/nodes.py finish "$NODEIP"
docker exec $NODE sh -c '! id nd1 >/dev/null 2>&1 && ! test -d /home/nd1' && echo "OK   the account is gone from the node" || { echo "FAIL the node still has the account"; exit 1; }
