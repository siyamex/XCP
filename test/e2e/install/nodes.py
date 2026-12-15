#!/usr/bin/env python3
"""The panel's side of the node end-to-end test (ADR-0119), run as root on the controller by nodes.sh in phases. nodes.sh runs a second
container as the node, hands its address to phase "add", copies the bundle to the node and installs it there with --node, and checks what the
node holds with docker exec. Phases: add NODEIP | account | down | up | finish."""
import json, os, subprocess, sys, time

from xcpe2e import Session, admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
PW = "node e2e password 1234"
phase = sys.argv[1]
NODEIP = sys.argv[2] if len(sys.argv) > 2 else ""


def sh(*cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def node():
    st, l = api("GET", "/server/nodes")
    return next((n for n in l["items"] if n["name"] == "E2E node"), None)


def acct(name):
    st, ex = api("GET", "/accounts?limit=500")
    return next((a for a in ex["items"] if a["username"] == name), None)


def make(name, node_id=None):
    body = {"username": name, "domain": name + ".xcp.test", "package_id": pkg, "password": PW}
    if node_id:
        body["node_id"] = node_id
    st, a = api("POST", "/accounts", body)
    return st, a


st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]

if phase == "add":
    st, r = api("POST", "/server/nodes", {"name": "E2E node", "address": NODEIP, "public_ip": NODEIP})
    check(st == 201 and r["node"]["status"] == "pending" and "PRIVATE KEY" in r["bundle"]["key"], "a node is added with a bundle", f"{st}")
    open("/tmp/node-bundle.json", "w").write(json.dumps(r["bundle"]))
    check(oct(os.stat("/tmp/node-bundle.json").st_mode & 0o777) in ("0o644", "0o600"), "the bundle is a file to copy", "")
    st, r2 = api("POST", "/server/nodes", {"name": "E2E node", "address": "other.example"})
    check(st == 409, "a name twice is refused", f"{st}")
    st, n = api("GET", "/server/nodes")
    check(len(n["items"]) == 1 and "key" not in json.dumps(n), "the list has no key material", "")
    st, r3 = make("early1", n["items"][0]["id"])
    check(st == 409, "an account cannot be placed on a node that has not answered yet", f"{st} {r3}")

elif phase == "account":
    n = node()
    st, n = api("POST", f"/server/nodes/{n['id']}/check")
    check(st == 200 and n["status"] == "online" and n["version"] and n["hostname"], "the node answers over mutual TLS", f"{st} {n}")
    st, lc = make("lc1")
    wait_job(lc["job_id"])
    st, a = make("nd1", n["id"])
    check(st == 202 and a["node_id"] == n["id"], "an account is made on the node", f"{st} {a}")
    j = wait_job(a["job_id"])
    check(j["status"] == "succeeded", "its job succeeds", f"{j}")
    st, row = api("GET", f"/accounts/{a['id']}")
    check(row["status"] == "active" and row["node_id"] == n["id"], "and it is active", f"{row}")
    check(sh("id", "nd1").returncode != 0 and not os.path.exists("/home/nd1"), "nothing of it is on this server", "")
    check(sh("id", "lc1").returncode == 0 and os.path.exists("/home/lc1"), "an account made here is here", "")
    st, zones = api("GET", f"/dns/zones?account_id={a['id']}")
    z = zones["items"][0]
    st, zz = api("GET", f"/dns/zones/{z['id']}")
    apex = [r for r in zz["records"] if r["name"] in ("@", "nd1.xcp.test") and r["type"] == "A"]
    check(apex and apex[0]["content"] == NODEIP, "its zone points at the node's address", f"{apex}")
    out = sh("dig", "@127.0.0.1", "+short", "+norecurse", "nd1.xcp.test", "A").stdout.split()
    check(out == [NODEIP], "this server's DNS answers with it", f"{out}")
    # What the node does not do yet is refused, clearly.
    u = Session()
    u.login("nd1", PW)
    for what, method, path in (("the file manager", "GET", f"/accounts/{a['id']}/files?path=/"), ("a mailbox", "GET", f"/accounts/{a['id']}/mail"),
                               ("lists", "GET", f"/accounts/{a['id']}/lists"), ("the terminal", "GET", f"/accounts/{a['id']}/terminal?cols=80&rows=24")):
        st, r = u.call(method, path)
        check(st in (404, 409) and (st == 404 or r.get("code") == "node_unsupported"), f"{what} is refused for an account on a node", f"{st} {r}")
    st, r = api("DELETE", f"/server/nodes/{n['id']}")
    check(st == 409 and r.get("code") == "in_use", "a node with an account is not removed", f"{st} {r}")
    st, r = api("POST", f"/accounts/{lc['id']}/rename", {"username": "lc1b"})
    wait_job(r.get("job_id", ""))
    check(sh("id", "lc1b").returncode == 0, "a local account is renamed as before", f"{st}")
    api("POST", f"/accounts/{lc['id']}/rename", {"username": "lc1"})
    wait_job(api("GET", f"/accounts/{lc['id']}")[1].get("job_id", ""))

elif phase == "down":
    # The node is stopped: its account's calls fail, the rest of the panel goes on.
    a = acct("nd1")
    st, r = api("POST", f"/accounts/{a['id']}/suspend", {"reason": "node is down"})
    j = wait_job(r.get("job_id", ""))
    time.sleep(1)
    st, row = api("GET", f"/accounts/{a['id']}")
    check(j["status"] != "succeeded" or row["status"] == "error", "a change to an account on a stopped node does not succeed", f"{j.get('status')} {row['status']}")
    check(sh("id", "nd1").returncode != 0, "and was not done here instead", "")
    t0 = time.time()
    st, b = make("lc2")
    j = wait_job(b["job_id"])
    check(j["status"] == "succeeded" and time.time() - t0 < 60, "an account is still made on this server", f"{j.get('status')}")
    st, r = api("POST", f"/server/nodes/{node()['id']}/check")
    check(r["status"] == "offline" and r["detail"], "the node is seen to be offline, with why", f"{r}")
    st, c = make("late1", node()["id"])
    check(st == 409 and c.get("code") == "node_down", "no account is placed on it meanwhile", f"{st} {c}")

elif phase == "up":
    st, r = api("POST", f"/server/nodes/{node()['id']}/check")
    check(r["status"] == "online", "the node is back", f"{r}")
    a = acct("nd1")
    st, r = api("POST", f"/accounts/{a['id']}/unsuspend")
    wait_job(r.get("job_id", ""))
    deadline = time.time() + 30
    while time.time() < deadline and api("GET", f"/accounts/{a['id']}")[1]["status"] != "active":
        time.sleep(1)
    check(api("GET", f"/accounts/{a['id']}")[1]["status"] == "active", "the account is active again", "")

elif phase == "finish":
    a = acct("nd1")
    st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "nd1"})
    j = wait_job(t["job_id"])
    check(j["status"] == "succeeded" and acct("nd1") is None, "terminating the account on the node works", f"{j}")
    n = node()
    st, r = api("DELETE", f"/server/nodes/{n['id']}")
    check(st == 204, "then the node is removed", f"{st} {r}")
    for name in ("lc1", "lc2"):
        x = acct(name)
        if x:
            st, t = api("POST", f"/accounts/{x['id']}/terminate", {"confirm": name})
            wait_job(t["job_id"])
finish()
