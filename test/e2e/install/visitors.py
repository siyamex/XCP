#!/usr/bin/env python3
"""End-to-end test of visitor statistics (USR-STAT-02, ADR-0049), run as
root on a server where XCP is installed: visits to a site appear in its
GoAccess report; another account's visits and another domain's do not; the
report is served sandboxed (no panel cookies, no network) and only to its
account."""
import time, urllib.error, urllib.request, uuid

from xcpe2e import API, Session, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "visitors test password 1234"
RUN = uuid.uuid4().hex[:8]  # the logs outlive the accounts: paths unique to this run


def raw(sess, path):
    req = urllib.request.Request(API + path)
    try:
        with sess.opener.open(req) as r:
            return r.status, dict(r.headers), r.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read().decode(errors="replace")


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("vis1", "vis2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts, sessions = {}, {}
for u in ("vis1", "vis2"):
    st, a = api("POST", "/accounts", {"username": u, "domain": f"{u}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[u] = a["id"]
    s = Session()
    s.login(u, PW)
    sessions[u] = s

for i in range(5):
    site("vis1.xcp.test", f"/hello-page-{RUN}?n={i}")
site("vis1.xcp.test", f"/missing-page-404-{RUN}")
req = urllib.request.Request("http://127.0.0.1/ua-test", headers={"Host": "vis1.xcp.test", "User-Agent": "<script>alert(1)</script> EvilBot/1.0"})
try:
    urllib.request.urlopen(req, timeout=10).read()
except urllib.error.HTTPError:
    pass
site("vis2.xcp.test", f"/secret-of-vis2-{RUN}")
time.sleep(1)

base = f"/accounts/{accts['vis1']}/stats/visitors"
st, h, body = raw(sessions["vis1"], base + "?domain=vis1.xcp.test&days=7")
check(st == 200 and h.get("Content-Type", "").startswith("text/html"), "the customer gets its visitor report", f"{st} {body[:200]}")
csp = h.get("Content-Security-Policy", "")
check("sandbox allow-scripts" in csp and "default-src 'none'" in csp and "frame-ancestors 'self'" in csp and "allow-same-origin" not in csp and "connect-src" not in csp,
      "the report is sandboxed without network", csp)
check(h.get("X-Frame-Options") == "SAMEORIGIN", "only the panel may frame it", str(h.get("X-Frame-Options")))
check("Visitors of vis1.xcp.test" in body and f"/hello-page-{RUN}" in body and f"/missing-page-404-{RUN}" in body, "the visits are in it", body[-300:])
check(f"/secret-of-vis2-{RUN}" not in body, "another account's visits are not")
check("<script>alert(1)</script>" not in body, "a visitor's script is not in the page as markup")

st, h, body = raw(sessions["vis1"], f"/accounts/{accts['vis1']}/stats/visitors?days=7")
check(st == 200 and "Visitors of vis1" in body and f"/hello-page-{RUN}" in body and f"/secret-of-vis2-{RUN}" not in body, "all of the account's domains", f"{st}")
st, h, body = raw(sessions["vis1"], base + "?domain=vis2.xcp.test&days=7")
check(st == 400, "another account's domain is refused", f"{st} {body[:200]}")
st, h, body = raw(sessions["vis1"], base + "?days=99")
check(st == 400, "too many days are refused", f"{st}")
st, h, body = raw(sessions["vis2"], base + "?days=7")
check(st == 404, "another customer gets no report", f"{st}")
st, h, body = raw(Session(), base + "?days=7")
check(st == 401, "no session, no report", f"{st}")

# Kept ten minutes; fresh=1 makes it again with new visits.
site("vis1.xcp.test", f"/later-visit-{RUN}")
time.sleep(1)
st, h, body = raw(sessions["vis1"], base + "?domain=vis1.xcp.test&days=7")
check(f"/later-visit-{RUN}" not in body, "the report is kept for a while")
st, h, body = raw(sessions["vis1"], base + "?domain=vis1.xcp.test&days=7&fresh=1")
check(st == 200 and f"/later-visit-{RUN}" in body, "fresh=1 makes it again", f"{st}")

clean()
finish()
