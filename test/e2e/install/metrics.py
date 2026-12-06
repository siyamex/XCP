#!/usr/bin/env python3
"""End-to-end test of the Prometheus metrics (ADM-SVC-09, ADR-0067), run as
root on a server where XCP is installed: a read-only API token scrapes
them, a session works too, nothing without credentials, not for customers;
the series are in the text format, from the real host; the accounts gauge
follows a new account. (The agent being down is unit-tested.)"""
import re, time, urllib.error, urllib.request

from xcpe2e import API, ADMIN_PASSWORD, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "metrics test password 1234"


def scrape(token=None):
    req = urllib.request.Request(API + "/server/metrics")
    if token:
        req.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(req, context=_ctx) as r:
            return r.status, r.headers.get("Content-Type", ""), r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, "", e.read().decode()


def series(text):
    out = {}
    for line in text.splitlines():
        if line and not line.startswith("#"):
            k, _, v = line.rpartition(" ")
            out[k] = v
    return out


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "met1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "met1"})
        wait_job(t["job_id"])

st, tok = api("POST", "/me/tokens", {"name": "metrics e2e", "scope": "read", "password": ADMIN_PASSWORD})
check(st == 201 and tok.get("secret"), "a read-only token for Prometheus", f"{st}")
secret = tok["secret"]
try:
    code, ctype, body = scrape()
    check(code == 401, "no credentials, no metrics", f"{code}")
    code, ctype, body = scrape(secret)
    check(code == 200 and ctype.startswith("text/plain; version=0.0.4"), "the token scrapes them in the text format", f"{code} {ctype}")
    s = series(body)
    check(s.get("xcp_agent_up") == "1" and float(s.get("xcp_uptime_seconds", 0)) > 0, "the host is measured", body[:300])
    check(float(s.get("xcp_cpu_cores", 0)) >= 1 and float(s.get("xcp_memory_total_bytes", 0)) > 1e8, "cores and memory are the real ones")
    check(any(k.startswith('xcp_filesystem_size_bytes{mount="/"') for k in s), "the root file system is there")
    check(s.get('xcp_service_up{service="web"}') == "1" and s.get('xcp_service_up{service="panel-api"}') == "1", "running services are up", str([k for k in s if "service_up" in k]))
    lines = [l for l in body.splitlines() if l and not l.startswith("#")]
    check(len(lines) == len(s), "no series appears twice", f"{len(lines)} lines, {len(s)} series")
    check(all(body.count(f"# TYPE {n} ") == 1 for n in set(re.findall(r"^# TYPE (\S+)", body, re.M))), "one TYPE line per family")
    check("pid" not in body, "no process labels")

    # A session works too.
    with admin_session.opener.open(urllib.request.Request(API + "/server/metrics")) as r:
        check(r.status == 200 and b"xcp_agent_up" in r.read(), "an admin's session can read them", f"{r.status}")

    # A customer cannot.
    st, a = api("POST", "/accounts", {"username": "met1", "domain": "met1.xcp.test", "package_id": next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")["id"], "password": PW})
    wait_job(a["job_id"])
    user = Session()
    user.login("met1", PW)
    st, _ = user.call("GET", "/server/metrics")
    check(st == 403, "a customer cannot", f"{st}")

    # The accounts gauge follows (the text is kept for ten seconds).
    time.sleep(11)
    s2 = series(scrape(secret)[2])
    check(int(float(s2.get('xcp_accounts{status="active"}', 0))) >= 1, "the accounts gauge counts the new account", str([k for k in s2 if "accounts" in k]))
finally:
    api("DELETE", f"/me/tokens/{tok['id']}")
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "met1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "met1"})
            wait_job(t["job_id"])
finish()
