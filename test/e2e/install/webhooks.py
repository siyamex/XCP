#!/usr/bin/env python3
"""End-to-end test of reseller webhooks (RSL-DEV-02, ADR-0105), run as root on a server where
XCP is installed. A reseller makes a webhook (the secret is shown once and never again), another
reseller and the admin do not see it, a customer cannot use any of it; making, suspending,
reactivating and removing a customer's account each queue an event with the account in it;
an address that points at this server itself is never called (a test event fails with "not a public
address" and the listener on 127.0.0.1 hears nothing); bad addresses are refused. Delivery to a
real receiver, with the signature, is covered by the unit tests (the guard forbids a receiver here)."""
import http.server, os, threading, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "webhooks test password 1234"
HOSTS = "/etc/hosts"
NAME = "hook-e2e.xcp.test"

heard = []


class Quiet(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        heard.append(self.path)
        self.send_response(200)
        self.end_headers()

    def log_message(self, *a):
        pass


srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Quiet)
PORT = srv.server_address[1]
threading.Thread(target=srv.serve_forever, daemon=True).start()


def set_hosts(on):
    keep = [l for l in open(HOSTS).read().splitlines() if "xcp-webhooks-e2e" not in l]
    if on:
        keep.append(f"127.0.0.1 {NAME} # xcp-webhooks-e2e")
    open(HOSTS, "w").write("\n".join(keep) + "\n")
    time.sleep(6)  # Go re-reads /etc/hosts at most every five seconds: the panel must see the change before the next step


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] in ("whc1", "whc2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    for s in (res1, res2):
        st, l = s.call("GET", "/webhooks")
        for h in l.get("items", []) if st == 200 else []:
            s.call("DELETE", f"/webhooks/{h['id']}")
    st, l = api("GET", "/webhooks")
    for h in l.get("items", []) if st == 200 else []:
        api("DELETE", f"/webhooks/{h['id']}")


def deliveries(sess, hid):
    st, d = sess.call("GET", f"/webhooks/{hid}/deliveries")
    return d["items"] if st == 200 else []


def wait_event(sess, hid, event, secs=40, tried=False):
    """The newest delivery of an event; with tried, once the first attempt has been made."""
    end = time.time() + secs
    got = []
    while time.time() < end:
        got = [d for d in deliveries(sess, hid) if d["event"] == event]
        if got and (not tried or got[0]["attempts"] > 0):
            return got[0]
        time.sleep(1)
    return got[0] if got else None


res1, res2 = Session(), Session()
st, rs = api("GET", "/resellers")
have = {r["username"]: r for r in rs["items"]}
for name in ("whres1", "whres2"):
    if name not in have:
        limits = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": f"{name}@example.test", "limits": limits})
        check(st == 201, f"reseller {name} created", f"{st} {str(r)[:200]}")
res1.login("whres1", PW)
res2.login("whres2", PW)
clean()
set_hosts(True)
try:
    st, fl = api("GET", "/feature-lists")
    flist = fl["items"][0]["id"]
    for s in (res1,):
        st, pk = s.call("GET", "/packages")
        for p in pk["items"]:
            if p["name"] == "WH plan":
                s.call("DELETE", f"/packages/{p['id']}")
    st, pkg = res1.call("POST", "/packages", {"name": "WH plan", "feature_list_id": flist, "limits": {"disk_mb": 2048, "bandwidth_mb": 10240, "shell": "none"}})
    check(st == 201, "the reseller has a package", f"{st} {str(pkg)[:200]}")

    st, r = res1.call("GET", "/webhooks")
    check(st == 200 and r["items"] == [] and "account.created" in r["events"] and r["max"] == 10, "nothing at first, and the list of events", f"{st} {r}")
    bad = [("ftp://example.com/x", ["account.created"]), ("http://localhost/x", ["account.created"]), ("http://127.0.0.1/x", ["account.created"]),
           ("https://10.1.2.3/x", ["account.created"]), ("http://169.254.169.254/", ["account.created"]), ("https://user:pw@example.com/x", ["account.created"]),
           ("https://example.com/x", []), ("https://example.com/x", ["account.exploded"])]
    for url, evs in bad:
        st, r = res1.call("POST", "/webhooks", {"url": url, "events": evs})
        check(st == 400, f"{url} {evs} is refused", f"{st} {r}")

    # An address that resolves to this server: saved (the name looks fine), never called.
    st, h = res1.call("POST", "/webhooks", {"url": f"http://{NAME}:{PORT}/in", "events": ["account.created", "account.suspended", "account.unsuspended", "account.terminated"]})
    check(st == 201 and h["secret"].startswith("whsec_") and h["enabled"], "a webhook is made and the secret shown", f"{st} {h}")
    hid, secret = h["id"], h["secret"]
    st, l = res1.call("GET", "/webhooks")
    check(st == 200 and len(l["items"]) == 1 and secret not in str(l) and "secret" not in l["items"][0], "the secret is not shown again", f"{st}")
    st, t = res1.call("POST", f"/webhooks/{hid}/test")
    check(st == 200 and t["status"] == "failed" and "not a public address" in t["detail"], "a test event to an address on this server is refused", f"{st} {t}")
    time.sleep(1)
    check(heard == [], "and the listener on 127.0.0.1 heard nothing", str(heard))

    # Others.
    st, r = res2.call("GET", "/webhooks")
    check(st == 200 and r["items"] == [], "another reseller does not see it")
    st, r = res2.call("PUT", f"/webhooks/{hid}", {"enabled": False})
    check(st == 404, "nor change it", f"{st}")
    st, r = res2.call("DELETE", f"/webhooks/{hid}")
    check(st == 404, "nor remove it", f"{st}")
    st, r = api("GET", "/webhooks")
    check(st == 200 and r["items"] == [], "the admin's list is the admin's own")
    st, r = api("GET", f"/webhooks/{hid}/deliveries")
    check(st == 404, "and does not reach it")

    # Events of a customer's account.
    st, a = res1.call("POST", "/accounts", {"username": "whc1", "domain": "whc1.xcp.test", "package_id": pkg["id"], "password": PW})
    check(st in (200, 201, 202), "the reseller makes an account", f"{st} {a}")
    wait_job(a["job_id"])
    d = wait_event(res1, hid, "account.created", tried=True)
    check(d is not None and d["payload"]["account"]["username"] == "whc1" and d["payload"]["account"]["domain"] == "whc1.xcp.test" and d["payload"]["event"] == "account.created",
          "making it queues account.created with the account in it", str(d)[:300])
    check(d is not None and d["status"] in ("pending", "failed") and "not a public address" in d["detail"], "which is refused like the test", str(d)[:300])
    check("password" not in str(d), "and has no password")
    st, r = res1.call("POST", f"/accounts/{a['id']}/suspend", {"reason": "e2e overdue"})
    check(st in (200, 202), "suspend", f"{st} {r}")
    d = wait_event(res1, hid, "account.suspended")
    check(d is not None and d["payload"]["data"]["reason"] == "e2e overdue" and d["payload"]["account"]["status"] in ("suspended", "active"), "suspending queues account.suspended with the reason", str(d)[:300])
    st, r = res1.call("POST", f"/accounts/{a['id']}/unsuspend")
    d = wait_event(res1, hid, "account.unsuspended")
    check(d is not None, "reactivating queues account.unsuspended", str(deliveries(res1, hid))[:300])
    st, r = res1.call("POST", f"/accounts/{a['id']}/terminate", {"confirm": "whc1"})
    wait_job(r["job_id"])
    d = wait_event(res1, hid, "account.terminated")
    check(d is not None and d["payload"]["account"]["username"] == "whc1", "removing it queues account.terminated", str(deliveries(res1, hid))[:300])

    # Switching off and rotating.
    st, r = res1.call("PUT", f"/webhooks/{hid}", {"rotate_secret": True, "enabled": False})
    check(st == 200 and r["secret"].startswith("whsec_") and r["secret"] != secret and not r["enabled"], "a new secret is shown once and the webhook switched off", f"{st} {r}")
    n = len(deliveries(res1, hid))
    st, a2 = res1.call("POST", "/accounts", {"username": "whc2", "domain": "whc2.xcp.test", "package_id": pkg["id"], "password": PW})
    wait_job(a2["job_id"])
    time.sleep(3)
    check(len(deliveries(res1, hid)) == n, "a switched-off webhook gets nothing", f"{n} -> {len(deliveries(res1, hid))}")
    st, _ = res1.call("POST", f"/accounts/{a2['id']}/terminate", {"confirm": "whc2"})

    # Customers have none of it.
    st, cp = api("POST", "/accounts", {"username": "whc1", "domain": "whc1b.xcp.test", "package_id": next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")["id"], "password": PW})
    if st in (200, 201, 202):
        wait_job(cp["job_id"])
        cust = Session()
        cust.login("whc1", PW)
        for method, path, body in (("GET", "/webhooks", None), ("POST", "/webhooks", {"url": "https://example.com/x", "events": ["account.created"]}), ("DELETE", f"/webhooks/{hid}", None)):
            st, r = cust.call(method, path, body)
            check(st == 403, f"a customer cannot {method} {path}", f"{st}")
    else:
        check(False, "an admin-owned customer for the access check", f"{st} {cp}")

    st, r = res1.call("DELETE", f"/webhooks/{hid}")
    check(st == 204, "the webhook is removed", f"{st}")
    st, r = res1.call("GET", f"/webhooks/{hid}/deliveries")
    check(st == 404, "with its history", f"{st}")
finally:
    set_hosts(False)
    srv.shutdown()
    clean()
finish()
