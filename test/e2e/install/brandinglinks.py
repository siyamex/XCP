#!/usr/bin/env python3
"""End-to-end test of links in the menu (ADM-UI-04, RSL-UI-01, ADR-0083), run as
root on a server where XCP is installed: the admin's links are in the branding
of the login page, of the admin's customers and of a reseller's customers; the
reseller's own links replace them for their customers only; removing them
brings the admin's back; script and malformed addresses are refused; customers
cannot set links."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "branding links test password 1234"
LIMITS = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
LIMITS.update({"shell": "none", "php_versions": [], "dedicated_ip": False})


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("bl1", "bl2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


def settings(s):
    st, cur = s.call("GET", "/branding/settings")
    return {k: cur[k] for k in ("product_name", "color", "footer", "login_message", "custom_css")}


clean()
st, rs = api("GET", "/resellers")
have = {x["username"]: x for x in rs["items"]}
if "blres" not in have:
    st, x = api("POST", "/resellers", {"username": "blres", "password": PW, "email": "blres@example.test",
                                        "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller", f"{st} {x}")
res = Session()
res.login("blres", PW)
st, fl = res.call("GET", "/feature-lists")
st, pk = res.call("GET", "/packages")
p = next((x for x in pk["items"] if x["name"] == "BL"), None)
if not p:
    st, p = res.call("POST", "/packages", {"name": "BL", "feature_list_id": fl["items"][0]["id"], "limits": LIMITS})
st, a1 = res.call("POST", "/accounts", {"username": "bl1", "domain": "bl1.xcp.test", "package_id": p["id"], "password": PW})
res.wait_job(a1["job_id"])
st, pk = api("GET", "/packages")
dpkg = next(x for x in pk["items"] if x["name"] == "Default")["id"]
st, a2 = api("POST", "/accounts", {"username": "bl2", "domain": "bl2.xcp.test", "package_id": dpkg, "password": PW})
wait_job(a2["job_id"])
c1, c2 = Session(), Session()
c1.login("bl1", PW)
c2.login("bl2", PW)

# Start clean (an earlier run).
res.call("PUT", "/branding/settings", {**settings(res), "links": []})
api("PUT", "/branding/settings", {**settings(admin_session), "links": []})

admin_links = [{"label": "Billing", "url": "https://billing.hostco.example/"}, {"label": "Support", "url": "mailto:support@hostco.example"}]
st, r = api("PUT", "/branding/settings", {**settings(admin_session), "links": admin_links})
check(st == 200 and r["links"] == admin_links, "the admin sets two links", f"{st} {str(r)[:200]}")
st, pub = admin_session.call("GET", "/branding")
check(st == 200 and pub["links"] == admin_links, "the login page has them", str(pub.get("links")))
st, v1 = c2.call("GET", "/me/branding")
check(v1["links"] == admin_links, "the admin's customer has them", str(v1.get("links")))
st, v2 = c1.call("GET", "/me/branding")
check(v2["links"] == admin_links, "a reseller's customer starts with them", str(v2.get("links")))

own = [{"label": "Help desk", "url": "https://help.resco.example"}]
st, r = res.call("PUT", "/branding/settings", {**settings(res), "links": own})
check(st == 200 and r["links"] == own, "the reseller sets their own", f"{st} {str(r)[:200]}")
st, v2 = c1.call("GET", "/me/branding")
check(v2["links"] == own, "their customer has only those", str(v2.get("links")))
st, v1 = c2.call("GET", "/me/branding")
check(v1["links"] == admin_links, "the admin's customer still has the admin's", str(v1.get("links")))
st, r = res.call("PUT", "/branding/settings", settings(res))
check(st == 200 and r["links"] == own, "saving without links leaves them", f"{st} {str(r.get('links'))}")

for what, url in {"a script address": "javascript:alert(1)", "a data address": "data:text/html,x", "an ftp address": "ftp://x.example/", "a relative address": "/admin", "credentials in it": "https://u:p@x.example/"}.items():
    st, r = api("PUT", "/branding/settings", {**settings(admin_session), "links": [{"label": "x", "url": url}]})
    check(st == 400, f"{what} is refused", f"{st}")
st, r = api("PUT", "/branding/settings", {**settings(admin_session), "links": [{"label": "x", "url": "https://x.example"}] * 9})
check(st == 400, "nine links are refused", f"{st}")
st, v1 = c2.call("GET", "/me/branding")
check(v1["links"] == admin_links, "a refused save changed nothing")

st, r = res.call("PUT", "/branding/settings", {**settings(res), "links": []})
check(st == 200 and r["links"] == [], "the reseller removes theirs", f"{st}")
st, v2 = c1.call("GET", "/me/branding")
check(v2["links"] == admin_links, "and the admin's show again", str(v2.get("links")))
st, r = c1.call("PUT", "/branding/settings", {"product_name": "", "color": "", "footer": "", "login_message": "", "custom_css": "", "links": own})
check(st == 403, "a customer cannot set links", f"{st}")

api("PUT", "/branding/settings", {**settings(admin_session), "links": []})
clean()
finish()
