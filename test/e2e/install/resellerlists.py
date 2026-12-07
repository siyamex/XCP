#!/usr/bin/env python3
"""End-to-end test of a reseller's own feature lists (RSL-PKG-02, ADR-0082), run
as root on a server where XCP is installed: a reseller sees the admin's lists
and makes their own from the features those offer; a feature the admin never
offers is refused; they cannot change or delete the admin's lists nor see
another reseller's; a package with their list gives a customer only those
features (the database pages are refused, the mail page is not); a list in use
is not deleted; customers are refused."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "reseller lists test password 1234"
LIMITS = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
LIMITS.update({"shell": "none", "php_versions": [], "dedicated_ip": False})


def clean(res1, res2):
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "rl1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "rl1"})
            wait_job(t["job_id"])
    for s in (res1, res2):
        st, pk = s.call("GET", "/packages")
        for p in pk["items"]:
            if p["name"].startswith("RL "):
                s.call("DELETE", f"/packages/{p['id']}")
        st, fl = s.call("GET", "/feature-lists")
        for f in fl["items"]:
            if f["own"] and f["name"].startswith("RL "):
                s.call("DELETE", f"/feature-lists/{f['id']}")


st, rs = api("GET", "/resellers")
have = {x["username"]: x for x in rs["items"]}
for name in ("rlres", "rlres2"):
    if name not in have:
        st, x = api("POST", "/resellers", {"username": name, "password": PW, "email": f"{name}@example.test",
                                            "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
        check(st == 201, f"reseller {name}", f"{st} {x}")
res1, res2 = Session(), Session()
res1.login("rlres", PW)
res2.login("rlres2", PW)
clean(res1, res2)

st, lists = res1.call("GET", "/feature-lists")
admins = [f for f in lists["items"] if not f["own"]]
check(st == 200 and admins and all(not f["own"] for f in lists["items"]), "a reseller sees the admin's lists, none of them theirs", f"{st} {str(lists)[:200]}")
offered = set(f for l in admins for f in l["features"])
check("email" in offered and "mysql" in offered, "that offer mail and databases", str(sorted(offered)))

# Their own list, from what is offered.
st, mine = res1.call("POST", "/feature-lists", {"name": "RL mail only", "features": ["domains", "email"]})
check(st == 201 and mine["own"] and mine["features"] == ["domains", "email"], "the reseller makes a list of two features", f"{st} {str(mine)[:200]}")
st, lists = res1.call("GET", "/feature-lists")
check(any(f["id"] == mine["id"] and f["own"] for f in lists["items"]), "it is in their list, marked theirs")
st, lists2 = res2.call("GET", "/feature-lists")
check(not any(f["id"] == mine["id"] for f in lists2["items"]), "another reseller does not see it")
st, lists3 = api("GET", "/feature-lists")
check(not any(f["id"] == mine["id"] for f in lists3["items"]), "nor the admin")

# Refused.
all_features = {f["key"] for f in api("GET", "/features")[1]["items"]}
not_offered = sorted(all_features - offered)
if not_offered:
    st, r = res1.call("POST", "/feature-lists", {"name": "RL too much", "features": [not_offered[0]]})
    check(st == 400, f"a feature the admin does not offer ({not_offered[0]}) is refused", f"{st}")
else:
    print("NOTE every feature is offered by the admin's lists; the refusal is unit-tested")
admin_list = admins[0]["id"]
st, r = res1.call("PUT", f"/feature-lists/{admin_list}", {"name": admins[0]["name"], "features": ["email"]})
check(st == 403, "the admin's list cannot be changed by a reseller", f"{st}")
st, r = res1.call("DELETE", f"/feature-lists/{admin_list}")
check(st == 403, "nor deleted", f"{st}")
st, r = res2.call("PUT", f"/feature-lists/{mine['id']}", {"name": "x", "features": ["email"]})
check(st == 404, "another reseller cannot change it", f"{st}")
st, r = res2.call("DELETE", f"/feature-lists/{mine['id']}")
check(st == 404, "nor delete it", f"{st}")

# A package with it gives a customer those features only.
st, pk = res1.call("POST", "/packages", {"name": "RL plan", "feature_list_id": mine["id"], "limits": LIMITS})
check(st == 201, "a package with their list", f"{st} {str(pk)[:150]}")
st, a = res1.call("POST", "/accounts", {"username": "rl1", "domain": "rl1.xcp.test", "package_id": pk["id"], "password": PW})
check(st == 202, "a customer on it", f"{st} {str(a)[:150]}")
res1.wait_job(a["job_id"])
cust = Session()
cust.login("rl1", PW)
st, r = cust.call("GET", f"/accounts/{a['id']}/databases")
check(st == 403, "the customer has no databases", f"{st}")
st, r = cust.call("GET", f"/accounts/{a['id']}/mail")
check(st == 200, "but has mail", f"{st}")
st, r = res2.call("POST", "/packages", {"name": "RL stolen", "feature_list_id": mine["id"], "limits": LIMITS})
check(st in (400, 404), "another reseller's package cannot use the list", f"{st}")

# In use: not deleted; change it and the customer follows.
st, r = res1.call("DELETE", f"/feature-lists/{mine['id']}")
check(st == 409, "a list in use is not deleted", f"{st}")
st, r = res1.call("PUT", f"/feature-lists/{mine['id']}", {"name": "RL mail only", "features": ["domains", "email", "mysql"]})
check(st == 200 and "mysql" in r["features"], "the list is changed", f"{st}")
st, r = cust.call("GET", f"/accounts/{a['id']}/databases")
check(st == 200, "and the customer has databases now", f"{st}")

st, r = cust.call("POST", "/feature-lists", {"name": "RL x", "features": ["email"]})
check(st == 403, "a customer cannot make lists", f"{st}")

clean(res1, res2)
st, lists = res1.call("GET", "/feature-lists")
check(not any(f["own"] for f in lists["items"] if f["name"].startswith("RL ")), "and it can be deleted when unused")
finish()
