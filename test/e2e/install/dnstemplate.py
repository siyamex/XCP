#!/usr/bin/env python3
"""End-to-end test of a reseller's zone template (RSL-DNS-03, ADR-0081), run as
root on a server where XCP is installed: without one, a customer's new zone has
the server's records; with one, PowerDNS serves the reseller's records for a new
customer and not the server's MX; the admin's customers are unchanged; NS
records and bad records are refused; a customer's reset of the zone follows the
template; clearing it goes back to the server's."""
import subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "dns template test password 1234"


def dig(name, typ):
    return subprocess.run(["dig", "@127.0.0.1", "+norecurse", "+short", name, typ], capture_output=True, text=True).stdout.strip()


def until(fn, seconds=40):
    for _ in range(seconds * 2):
        r = fn()
        if r:
            return r
        time.sleep(0.5)
    return None


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("dt1", "dt2", "dt3", "dt4"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, rs = api("GET", "/resellers")
have = {x["username"]: x for x in rs["items"]}
if "dtres" not in have:
    st, x = api("POST", "/resellers", {"username": "dtres", "password": PW, "email": "dtres@example.test",
                                        "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller", f"{st} {x}")
res = Session()
res.login("dtres", PW)
res.call("PUT", "/reseller/dns-template", {"records": []})  # as left by an earlier run

st, fl = res.call("GET", "/feature-lists")
st, pk = res.call("GET", "/packages")
p = next((x for x in pk["items"] if x["name"] == "DT"), None)
if not p:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, p = res.call("POST", "/packages", {"name": "DT", "feature_list_id": fl["items"][0]["id"], "limits": limits})


def customer(user):
    st, a = res.call("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": p["id"], "password": PW})
    check(st == 202, f"customer {user}", f"{st} {str(a)[:150]}")
    res.wait_job(a["job_id"])
    return a


st, v = res.call("GET", "/reseller/dns-template")
check(st == 200 and not v["custom"] and len(v["records"]) == len(v["server"]) > 0, "the server's template applies at first", f"{st} {str(v)[:200]}")
customer("dt1")
check(until(lambda: dig("dt1.xcp.test", "MX")), "a new customer's zone has the server's MX", dig("dt1.xcp.test", "MX"))

own = [{"name": "@", "type": "A", "content": "{ip4}"}, {"name": "www", "type": "CNAME", "content": "{domain}"}, {"name": "@", "type": "TXT", "content": "v=spf1 -all"}]
st, v = res.call("PUT", "/reseller/dns-template", {"records": own})
check(st == 200 and v["custom"] and len(v["records"]) == 3, "the reseller sets their own", f"{st} {str(v)[:200]}")
customer("dt2")
check(until(lambda: "spf1 -all" in dig("dt2.xcp.test", "TXT")), "a new customer's zone has the reseller's TXT", dig("dt2.xcp.test", "TXT"))
check(dig("dt2.xcp.test", "MX") == "", "and not the server's MX", dig("dt2.xcp.test", "MX"))
check(dig("dt1.xcp.test", "MX") != "", "the earlier zone is unchanged", dig("dt1.xcp.test", "MX"))

st, pk2 = api("GET", "/packages")
dpkg = next(x for x in pk2["items"] if x["name"] == "Default")["id"]
st, a3 = api("POST", "/accounts", {"username": "dt3", "domain": "dt3.xcp.test", "package_id": dpkg, "password": PW})
wait_job(a3["job_id"])
check(until(lambda: dig("dt3.xcp.test", "MX")), "the admin's customer has the server's template", dig("dt3.xcp.test", "MX"))

# A customer resets their old zone to the reseller's template.
c1 = Session()
c1.login("dt1", PW)
st, zl = c1.call("GET", "/dns/zones")
zid = zl["items"][0]["id"] if st == 200 and zl["items"] else None
if zid:
    st, r = c1.call("POST", f"/dns/zones/{zid}/reset", {"confirm": "dt1.xcp.test"})
    check(st == 200, "a customer resets the zone", f"{st} {r}")
    check(until(lambda: "spf1 -all" in dig("dt1.xcp.test", "TXT") and dig("dt1.xcp.test", "MX") == ""), "to the reseller's template", dig("dt1.xcp.test", "MX"))
else:
    check(False, "the customer's zone is listed", f"{st} {zl}")

# Refused.
for what, recs in {"an NS record": [{"name": "@", "type": "NS", "content": "ns.evil.example."}],
                   "a bad address": [{"name": "@", "type": "A", "content": "nope"}],
                   "a bad type": [{"name": "@", "type": "NOPE", "content": "x"}]}.items():
    st, r = res.call("PUT", "/reseller/dns-template", {"records": recs})
    check(st == 400, f"{what} is refused", f"{st}")
st, r = c1.call("GET", "/reseller/dns-template")
check(st == 403, "a customer cannot read it", f"{st}")
st, r = api("PUT", "/reseller/dns-template", {"records": own})
check(st == 403, "nor an admin set it", f"{st}")

# Back to the server's.
st, v = res.call("PUT", "/reseller/dns-template", {"records": []})
check(st == 200 and not v["custom"], "clearing it uses the server's again", f"{st}")
customer("dt4")
check(until(lambda: dig("dt4.xcp.test", "MX")), "and a new customer has the server's MX", dig("dt4.xcp.test", "MX"))

clean()
finish()
