#!/usr/bin/env python3
"""End-to-end test of moving accounts between owners (ADM-ACC-08), run as
root on a server where XCP is installed: two admin accounts go to a reseller
in one move (one stays when the reseller's limit is reached), are set up
again with the reseller's package and keep working, then go back."""
from xcpe2e import Session, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "move test password 1234"

st, rs = api("GET", "/resellers")
res = next((r for r in rs["items"] if r["username"] == "mvr1"), None)
if not res:
    st, res = api("POST", "/resellers", {"username": "mvr1", "password": PW, "email": "mvr1@example.test",
                                          "limits": {"max_accounts": 1, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller for one account", f"{st} {res}")
reseller = Session()
reseller.login("mvr1", PW)
st, fl = reseller.call("GET", "/feature-lists")
st, pk = reseller.call("GET", "/packages")
rpkg = next((p for p in pk["items"] if p["name"] == "Moved"), None)
if not rpkg:
    limits = {k: None for k in ("bandwidth_mb", "inodes", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"disk_mb": 300, "shell": "none", "php_versions": [], "dedicated_ip": False})
    st, rpkg = reseller.call("POST", "/packages", {"name": "Moved", "feature_list_id": fl["items"][0]["id"], "limits": limits})

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("mvc1", "mvc2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids = []
for n in ("mvc1", "mvc2"):
    st, a = api("POST", "/accounts", {"username": n, "domain": n + ".xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    ids.append(a["id"])

st, r = api("GET", f"/packages?owner={res['id']}")
check(st == 200 and [p["id"] for p in r["items"]] == [rpkg["id"]], "the admin lists the reseller's packages", str(r)[:200])
st, _ = reseller.call("GET", f"/packages?owner={res['id']}")
check(st == 403, "a reseller cannot use owner=", f"{st}")
st, _ = reseller.call("POST", "/accounts/move", {"account_ids": ids, "owner_id": res["id"], "package_id": rpkg["id"]})
check(st == 403, "a reseller cannot move accounts", f"{st}")
st, r = api("POST", "/accounts/move", {"account_ids": ids, "owner_id": res["id"], "package_id": default})
check(st == 400, "the package must be the new owner's", f"{st} {r}")

st, r = api("POST", "/accounts/move", {"account_ids": ids, "owner_id": res["id"], "package_id": rpkg["id"]})
items = r.get("items", []) if st == 200 else []
check(len(items) == 2 and not items[0].get("error") and items[0].get("job_id") and "limit" in items[1].get("error", ""), "the first moves, the second is over the reseller's limit", f"{st} {r}")
if items and items[0].get("job_id"):
    j = wait_job(items[0]["job_id"])
    check(j["status"] == "succeeded", "the moved account is set up again", str(j)[:300])
st, r = reseller.call("GET", "/accounts")
mine = {a["id"]: a for a in r["items"]}
check(ids[0] in mine and ids[1] not in mine and mine[ids[0]]["package_id"] == rpkg["id"], "the reseller now has it, with its package", str(list(mine)))
st, a = api("GET", f"/accounts/{ids[1]}")
check(a.get("owner_id", "") == "", "the other stays with the admins", str(a)[:200])
st, body = site("mvc1.xcp.test")
check(st in (200, 403), "its site still answers", f"{st}")
cust = Session()
check(cust.login("mvc1", PW) == 200, "its customer still signs in")
st, r = reseller.call("GET", "/accounts/usage?min=0")
check(st == 200 and any(x["id"] == ids[0] for x in r["items"]), "and is in the reseller's lists", str(r)[:200])

st, r = api("POST", "/accounts/move", {"account_ids": [ids[0]], "owner_id": "", "package_id": default})
check(st == 200 and not r["items"][0].get("error"), "back to the admins", f"{st} {r}")
wait_job(r["items"][0]["job_id"])
st, r = reseller.call("GET", "/accounts")
check(not r["items"], "the reseller no longer has it", str(r)[:200])
st, r = api("GET", f"/audit?account_id={ids[0]}&action=account.move")
check(len(r["items"]) == 2, "both moves are audited", str(r)[:300])

for i, n in zip(ids, ("mvc1", "mvc2")):
    st, t = api("POST", f"/accounts/{i}/terminate", {"confirm": n})
    wait_job(t["job_id"])
finish()
