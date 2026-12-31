#!/bin/sh
# End-to-end test of a node behind NAT (ADR-0154) with two containers: a controller that listens for nodes (api.node_listen) and a node that dials it and is
# never dialled. Usage (from the repo root, Docker running; the binaries in .dev/linux, as run.sh builds them):  sh test/e2e/install/nodes_outbound.sh
set -eu
CTL=xcp-nobd-ctl
NODE=xcp-nobd-node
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
start $NODE node2.test.example
for f in xcpe2e.py nodes_outbound.py; do docker cp "test/e2e/install/$f" "$CTL:/opt/xcp/$f"; done
CTLIP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $CTL)
echo "== the controller: install, and listen for nodes on 2445"
docker exec $CTL /opt/xcp/xcp-install --hostname panel.test.example --no-mail --no-ftp >/tmp/nobd-ctl-install.log 2>&1 || { tail -20 /tmp/nobd-ctl-install.log; exit 1; }
echo "e2e test password 42" | docker exec -i $CTL /opt/xcp/xcpctl admin create --username e2etest >/dev/null
docker exec $CTL sh -c "sed -i '/^\[api\]/a node_listen = \":2445\"' /etc/xcp/xcp.toml && systemctl restart xcp-api && timeout 60 sh -c 'until ss -ltn | grep -q :2445; do sleep 1; done'" || { echo "FAIL the controller does not listen on 2445"; docker exec $CTL journalctl -u xcp-api -n 5 --no-pager | cut -c1-200; exit 1; }
echo "OK   the controller listens on 2445 for nodes"
echo "== add the node (outbound)"
docker exec $CTL python3 /opt/xcp/nodes_outbound.py add "$CTLIP"
docker cp $CTL:/tmp/node-bundle.json /tmp/xcp-nobd-bundle.json
docker cp /tmp/xcp-nobd-bundle.json $NODE:/tmp/node-bundle.json
rm -f /tmp/xcp-nobd-bundle.json
echo "== the node: install --node"
docker exec $NODE /opt/xcp/xcp-install --hostname node2.test.example --node --node-bundle /tmp/node-bundle.json --no-ftp >/tmp/nobd-node-install.log 2>&1 || { tail -20 /tmp/nobd-node-install.log; exit 1; }
docker exec $NODE sh -c 'grep -q "^connect = " /etc/xcp/xcp.toml && ! grep -q "^listen = \":2444\"" /etc/xcp/xcp.toml && systemctl is-active xcp-agent && ! ss -ltn | grep -q ":2444 "' || { echo "FAIL the node should dial, not listen"; exit 1; }
echo "OK   the node's agent dials the panel and listens on no network port"
docker exec $CTL python3 /opt/xcp/nodes_outbound.py online
docker exec $CTL python3 /opt/xcp/nodes_outbound.py account
docker exec $NODE sh -c 'id ob1 >/dev/null && test -d /home/ob1' && echo "OK   the account's user and home are on the node" || { echo "FAIL the account is not on the node"; exit 1; }
echo "== the node's agent restarts: it dials again"
docker exec $NODE systemctl restart xcp-agent
docker exec $CTL python3 /opt/xcp/nodes_outbound.py online-again
echo "== the panel restarts: the node dials again"
docker exec $CTL sh -c 'systemctl restart xcp-api && timeout 60 sh -c "until ss -ltn | grep -q :2445; do sleep 1; done"'
docker exec $CTL python3 /opt/xcp/nodes_outbound.py online-again
echo "== finish"
