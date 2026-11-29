#!/usr/bin/env python3
"""End-to-end test of the API description and the audit log viewer
(ADM-DEV-04), run as root on a server where XCP is installed."""
import json, urllib.request

from xcpe2e import API, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "apiaudit test password 1234"

with urllib.request.urlopen(urllib.request.Request(API + "/openapi.json"), context=_ctx) as r:
    spec = json.loads(r.read())
check(spec.get("openapi", "").startswith("3") and "/audit" in spec["paths"] and "/accounts" in spec["paths"], "the API description is served without signing in", str(list(spec)[:5]))

bad = Session()
bad.login("e2etest", "a wrong password for the audit test")
st, r = api("GET", "/audit?action=auth.login&result=denied&limit=5")
check(st == 200 and r["items"] and all(e["action"].startswith("auth.login") and e["result"] == "denied" for e in r["items"]), "the audit log filters by action and result", str(r)[:300])
st, r = api("GET", "/audit?limit=3")
ids = [e["id"] for e in r["items"]]
st, older = api("GET", f"/audit?limit=3&before={ids[-1]}")
check(len(ids) == 3 and all(e["id"] < ids[-1] for e in older["items"]), "it pages back", f"{ids} {[e['id'] for e in older['items']]}")
st, v = api("GET", "/audit/verify")
check(st == 200 and v["ok"] and v["entries"] > 0, "the hash chain checks out", str(v))

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "aud1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "aud1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, a = api("POST", "/accounts", {"username": "aud1", "domain": "aud1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(a["job_id"])
st, r = api("GET", f"/audit?account_id={a['id']}")
check(st == 200 and any(e["action"] == "account.create" and e["account"] == "aud1" for e in r["items"]), "an account's entries, with its name", str(r)[:300])
user = Session()
user.login("aud1", PW)
st, _ = user.call("GET", "/audit")
check(st == 403, "customers cannot read the audit log", f"{st}")
st, _ = user.call("GET", "/audit/verify")
check(st == 403, "nor check it", f"{st}")
st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "aud1"})
wait_job(t["job_id"])
finish()
