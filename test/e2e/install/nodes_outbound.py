#!/usr/bin/env python3
"""The panel's side of the outbound-node end-to-end test (ADR-0154), run as root on the controller by nodes_outbound.sh in phases:
add CTLIP | online | account | online-again. The node is a second container that dials the controller; it is never dialled."""
import json, sys, time

from xcpe2e import admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
PW = "node e2e password 1234"
phase = sys.argv[1]


def node():
    st, l = api("GET", "/server/nodes")
    return next((n for n in l["items"] if n["name"] == "Behind NAT"), None)


def wait_online(what):
    n = node()
    for _ in range(45):
        st, n2 = api("POST", f"/server/nodes/{n['id']}/check")
        if st == 200 and n2.get("status") == "online":
            return n2
        time.sleep(2)
    check(False, what, f"{st} {n2}")
    return n2


if phase == "add":
    st, r = api("POST", "/server/nodes", {"name": "Behind NAT", "address": sys.argv[2], "outbound": True})
    check(st == 201 and r["node"]["outbound"] and r["node"]["address"] == sys.argv[2] + ":2445", "an outbound node is added", f"{st} {r}")
    b = r["bundle"]
    check(b.get("connect") == sys.argv[2] + ":2445" and b.get("listen") == "" and "PRIVATE KEY" in b["key"], "its bundle says where to dial and nothing to listen on", f"{b.get('connect')} {b.get('listen')}")
    open("/tmp/node-bundle.json", "w").write(json.dumps(b))

elif phase in ("online", "online-again"):
    n = wait_online("the node that dials the panel is online")
    check(n["status"] == "online" and n["hostname"] and n["version"], "it answers over its own connection", f"{n}")

elif phase == "account":
    n = node()
    pk = api("GET", "/packages")[1]
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, a = api("POST", "/accounts", {"username": "ob1", "domain": "ob1.xcp.test", "package_id": pkg, "password": PW, "node_id": n["id"]})
    check(st == 202 and a["node_id"] == n["id"], "an account is made on the node behind NAT", f"{st} {a}")
    j = wait_job(a["job_id"])
    check(j["status"] == "succeeded", "its job succeeds over the node's connection", f"{j}")
    st, row = api("GET", f"/accounts/{a['id']}")
    check(row["status"] == "active" and row["node_id"] == n["id"], "and it is active", f"{row}")

finish()
