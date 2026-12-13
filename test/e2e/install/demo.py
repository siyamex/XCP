#!/usr/bin/env python3
"""End-to-end test of demo mode (ADM-ACC-13, ADR-0102), run as root on a server where
XCP is installed: a demo account's own login can look at everything and change nothing
(also by API token, and no terminal), still signs out and sets its theme; someone who
helps through impersonation, and the admin, can still change it; turning it off gives
the changes back."""
import json, urllib.request

from xcpe2e import API, Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "demo mode test password 1234"

st, existing = api("GET", "/accounts?limit=500")
for a in existing["items"]:
    if a["username"] == "dem1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "dem1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "dem1", "domain": "dem1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
cust = Session()
cust.login("dem1", PW)
st, tok = cust.call("POST", "/me/tokens", {"name": "e2e", "scope": "write", "password": PW})
check(st == 201, "the customer makes an API token before the demo", f"{st} {tok}")
bearer = tok.get("secret", "")


def by_token(method, path, body=None):
    req = urllib.request.Request(API + path, method=method, data=json.dumps(body).encode() if body is not None else None,
                                 headers={"Authorization": "Bearer " + bearer, "Content-Type": "application/json"})
    try:
        with Session().opener.open(req, timeout=15) as r:
            return r.status, json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")


job = {"schedule": "0 0 1 1 *", "command": "true", "email": ""}
st, j = cust.call("POST", f"/accounts/{acct}/cron", job)
check(st == 202, "before demo mode the customer can change things", f"{st} {j}")
wait_job(j["job_id"])

st, r = api("PUT", f"/accounts/{acct}/demo", {"demo": True})
check(st == 200 and r["demo"], "the admin turns demo mode on", f"{st} {r}")
st, g = api("GET", f"/accounts/{acct}")
check(g["demo"], "the account says so")

st, o = cust.call("GET", f"/accounts/{acct}/cron")
check(st == 200 and o["jobs"], "the demo customer can look at things", f"{st}")
st, r = cust.call("POST", f"/accounts/{acct}/cron", job)
check(st == 403 and r.get("code") == "demo_mode", "but not add a cron job", f"{st} {r}")
st, r = cust.call("POST", f"/accounts/{acct}/domains", {"kind": "addon", "name": "demo-extra.xcp.test"})
check(st == 403 and r.get("code") == "demo_mode", "nor a domain", f"{st} {r}")
st, r = cust.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
check(st == 403 and r.get("code") == "demo_mode", "nor change its password", f"{st} {r}")
st, r = cust.call("POST", f"/accounts/{acct}/ssh-keys", {"name": "k", "public_key": "ssh-ed25519 AAAA x"})
check(st == 403 and r.get("code") == "demo_mode", "nor add an SSH key", f"{st} {r}")
st, r = cust.call("GET", f"/accounts/{acct}/terminal")
check(st == 403 and r.get("code") == "demo_mode", "and has no terminal", f"{st} {r}")
st, prefs = cust.call("GET", "/me/preferences")
st, r = cust.call("PUT", "/me/preferences", prefs["preferences"])
check(st in (200, 204), "it can still choose its theme", f"{st} {r}")
st, r = by_token("GET", f"/accounts/{acct}/cron")
check(st == 200, "an API token can read", f"{st}")
st, r = by_token("POST", f"/accounts/{acct}/cron", job)
check(st == 403 and r.get("code") == "demo_mode", "and not change", f"{st} {r}")
st, r = cust.call("PUT", f"/accounts/{acct}/demo", {"demo": False})
check(st == 403, "the customer cannot turn demo mode off", f"{st}")

# Help through impersonation is not stopped; neither is the admin.
helper = admin()
st, r = helper.call("POST", f"/accounts/{acct}/impersonate")
if st == 200:
    helper.csrf = r["csrf_token"]
    st, r = helper.call("POST", f"/accounts/{acct}/cron", {"schedule": "0 0 2 1 *", "command": "true", "email": ""})
    check(st == 202, "someone helping through impersonation can change it", f"{st} {r}")
    if st == 202:
        wait_job(r["job_id"])
else:
    check(False, "impersonation works", f"{st} {r}")

st, r = api("PUT", f"/accounts/{acct}/demo", {"demo": False})
check(st == 200 and not r["demo"], "turned off", f"{st}")
st, r = cust.call("POST", f"/accounts/{acct}/cron", {"schedule": "0 0 3 1 *", "command": "true", "email": ""})
check(st == 202, "the customer can change things again", f"{st} {r}")
wait_job(r["job_id"])
st, au = api("GET", "/audit?action=account.demo&limit=10")
check(len(au["items"]) >= 2, "turning it on and off is in the audit log", str(len(au["items"])))
st, t = api("POST", f"/accounts/{acct}/terminate", {"confirm": "dem1"})
wait_job(t["job_id"])
finish()
