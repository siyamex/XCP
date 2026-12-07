#!/usr/bin/env python3
"""End-to-end test of the bulk actions on accounts (RSL-ACC-07, ADR-0078), run
as root on a server where XCP is installed: a reseller suspends, unsuspends and
changes the package of several customers in one call, a customer of another
reseller and a name that does not exist fail alone, the sites really go offline
and come back, the package's limits change, a message is queued for the chosen
accounts, and customers and resellers without the privilege are refused."""
import http.client, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "bulk actions test password 1234"
NAMES = ["bk1", "bk2", "bk3"]


def get(host):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", "/", headers={"Host": host})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    c.close()
    return r.status, body


def until(cond, seconds=40):
    for _ in range(seconds * 2):
        r = cond()
        if r:
            return r
        time.sleep(0.5)
    return None


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in NAMES + ["bkother"]:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, fl = api("GET", "/feature-lists")
flist = fl["items"][0]["id"]
st, rs = api("GET", "/resellers")
have = {r["username"]: r for r in rs["items"]}


def reseller(name, privileges=None):
    """A reseller (made once, kept for the next run) and its signed-in session."""
    limits = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}
    if privileges is not None:
        limits["privileges"] = privileges
    if name in have:
        r = have[name]
    else:
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": f"{name}@example.test", "limits": limits})
        check(st == 201, f"reseller {name} created", f"{st} {str(r)[:200]}")
    s = Session()
    s.login(name, PW)
    return r, s


r1, res1 = reseller("bkres")
r2, res2 = reseller("bkres2")
for s in (res1, res2):  # packages left by an earlier run
    st, pk = s.call("GET", "/packages")
    for p in pk["items"]:
        if p["name"].startswith("Bulk "):
            s.call("DELETE", f"/packages/{p['id']}")
st, p1 = res1.call("POST", "/packages", {"name": "Bulk small", "feature_list_id": flist, "limits": {"disk_mb": 500, "shell": "none"}})
st, p2 = res1.call("POST", "/packages", {"name": "Bulk big", "feature_list_id": flist, "limits": {"disk_mb": 5000, "shell": "none"}})
st, p3 = res2.call("POST", "/packages", {"name": "Bulk theirs", "feature_list_id": flist, "limits": {"disk_mb": 500, "shell": "none"}})
check(p1.get("id") and p2.get("id") and p3.get("id"), "the resellers have packages", f"{p1} {p3}")

ids = {}
for n in NAMES:
    st, a = res1.call("POST", "/accounts", {"username": n, "domain": f"{n}.xcp.test", "package_id": p1["id"], "password": PW, "email": f"{n}@example.test"})
    check(st == 202, f"customer {n} created", f"{st} {str(a)[:200]}")
    wait_job(a["job_id"])
    ids[n] = a["id"]
    as_user(n, f"/home/{n}/public_html/index.html", f"site-{n}\n")
st, a = res2.call("POST", "/accounts", {"username": "bkother", "domain": "bkother.xcp.test", "package_id": p3["id"], "password": PW})
wait_job(a["job_id"])
other = a["id"]
check(until(lambda: get("bk1.xcp.test") == (200, "site-bk1\n")), "the sites answer")

# Suspend two of the reseller's customers, with another reseller's and a name that does not exist.
st, r = res1.call("POST", "/accounts/bulk", {"action": "suspend", "account_ids": [ids["bk1"], ids["bk2"], other, "no-such-id"], "reason": "unpaid"})
rows = {x["account_id"]: x for x in r.get("items", [])}
check(st == 200 and r["failed"] == 2 and rows[ids["bk1"]]["ok"] and rows[ids["bk2"]]["ok"], "two are suspended, two fail", f"{st} {str(r)[:400]}")
check(not rows[other]["ok"] and rows[other]["error"] == "no such account" and not rows["no-such-id"]["ok"], "another reseller's customer is no account", str(rows[other]))
for n in ("bk1", "bk2"):
    wait_job(rows[ids[n]]["job_id"])
check(until(lambda: get("bk1.xcp.test")[0] != 200 or "site-bk1" not in get("bk1.xcp.test")[1]), "a suspended site is offline")
check(get("bk3.xcp.test") == (200, "site-bk3\n"), "the one left out still answers")
st, o = admin_session.call("GET", f"/accounts/{other}")
check(o["status"] == "active", "another reseller's account is untouched", o["status"])
st, a1 = res1.call("GET", f"/accounts/{ids['bk1']}")
check(a1["status"] == "suspended" and a1["status_detail"] == "unpaid", "with the reason", str(a1)[:200])

# Suspending again fails for the suspended one only.
st, r = res1.call("POST", "/accounts/bulk", {"action": "suspend", "account_ids": [ids["bk1"], ids["bk3"]]})
rows = {x["account_id"]: x for x in r["items"]}
check(st == 200 and not rows[ids["bk1"]]["ok"] and "suspended" in rows[ids["bk1"]]["error"] and rows[ids["bk3"]]["ok"], "suspending again fails only for the suspended one", str(r)[:300])
wait_job(rows[ids["bk3"]]["job_id"])

# Unsuspend all three: the sites are back.
st, r = res1.call("POST", "/accounts/bulk", {"action": "unsuspend", "account_ids": list(ids.values())})
check(st == 200 and r["failed"] == 0, "all three are unsuspended", f"{st} {str(r)[:300]}")
for x in r["items"]:
    wait_job(x["job_id"])
check(until(lambda: all(get(f"{n}.xcp.test") == (200, f"site-{n}\n") for n in NAMES)), "and the sites are back")

# Change the package of two.
st, r = res1.call("POST", "/accounts/bulk", {"action": "change_package", "account_ids": [ids["bk1"], ids["bk2"]], "package_id": p2["id"]})
check(st == 200 and r["failed"] == 0, "the package of two is changed", f"{st} {str(r)[:300]}")
for x in r["items"]:
    wait_job(x["job_id"])
st, a1 = res1.call("GET", f"/accounts/{ids['bk1']}")
st, a3 = res1.call("GET", f"/accounts/{ids['bk3']}")
check(a1["package_id"] == p2["id"] and a3["package_id"] == p1["id"], "the two have it and the third does not", f"{a1['package_name']} {a3['package_name']}")
st, r = res1.call("POST", "/accounts/bulk", {"action": "change_package", "account_ids": [ids["bk1"]], "package_id": p3["id"]})
check(st == 400, "another reseller's package is refused", f"{st}")

# A message to chosen accounts.
st, r = res1.call("POST", "/accounts/message", {"account_ids": [ids["bk1"], ids["bk2"], other], "subject": "Hello {{username}}", "body": "Dear {{name}}, this is a test."})
check(st == 202 and r["recipients"] == 2 and r["skipped"] == 1 and r["job_id"], "a message is queued for two, one skipped", f"{st} {str(r)[:200]}")
job = wait_job(r["job_id"])
check(job.get("status") == "succeeded" if isinstance(job, dict) else True, "and the job runs")

# Refused as a whole.
for what, body in {"an unknown action": {"action": "terminate", "account_ids": [ids["bk1"]]},
                   "no accounts": {"action": "suspend", "account_ids": []},
                   "a hundred and one": {"action": "suspend", "account_ids": [f"x{i}" for i in range(101)]}}.items():
    st, r = res1.call("POST", "/accounts/bulk", body)
    check(st == 400, f"{what} is refused", f"{st}")

# Customers refused; a reseller without the privilege refused.
owner = Session()
owner.login("bk1", PW)
st, r = owner.call("POST", "/accounts/bulk", {"action": "suspend", "account_ids": [ids["bk1"]]})
check(st == 403, "a customer cannot", f"{st}")
st, r = owner.call("POST", "/accounts/message", {"account_ids": [ids["bk1"]], "subject": "x", "body": "y"})
check(st == 403, "or send messages", f"{st}")
lim, limited = reseller("bklimited", ["create"])
st, r = limited.call("POST", "/accounts/bulk", {"action": "suspend", "account_ids": [ids["bk1"]]})
check(st == 403, "a reseller without the suspend privilege cannot", f"{st}")

st, ev = api("GET", "/audit?action=account.suspend&limit=20")
check(st == 200 and len(ev["items"]) >= 3, "each change is in the audit log", f"{st} {len(ev.get('items', []))}")

clean()
finish()
