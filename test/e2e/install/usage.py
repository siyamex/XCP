#!/usr/bin/env python3
"""End-to-end test of the over-quota and over-bandwidth lists (RSL-ACC-08),
run as root on a server where XCP is installed: a reseller's customer that
writes more than its package's disk space is listed as over quota, for that
reseller and the admin, and not for another reseller."""
import datetime, subprocess, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "usage test password 1234"
NO_LIMITS = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}


def reseller(name):
    st, rs = api("GET", "/resellers")
    if not any(r["username"] == name for r in rs["items"]):
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": name + "@example.test", "limits": NO_LIMITS})
        check(st == 201, f"reseller {name}", f"{st} {r}")
    s = Session()
    s.login(name, PW)
    return s


r1, r2 = reseller("usr1"), reseller("usr2")
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "usc1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "usc1"})
        wait_job(t["job_id"])
st, fl = r1.call("GET", "/feature-lists")
st, pk = r1.call("GET", "/packages")
pkg = next((p for p in pk["items"] if p["name"] == "Tiny"), None)
if not pkg:
    limits = {k: None for k in ("inodes", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"disk_mb": 5, "bandwidth_mb": 1000, "shell": "none", "php_versions": [], "dedicated_ip": False})
    st, pkg = r1.call("POST", "/packages", {"name": "Tiny", "feature_list_id": fl["items"][0]["id"], "limits": limits})
    check(st == 201, "a 5 MB package", f"{st} {pkg}")
st, a = r1.call("POST", "/accounts", {"username": "usc1", "domain": "usc1.xcp.test", "package_id": pkg["id"], "password": PW})
wait_job(a["job_id"])
aid = a["id"]

# The quota stops writes at the limit; a file the size of the whole quota gets there.
try:
    as_user("usc1", "/home/usc1/big.bin", "x" * (6 << 20))
except subprocess.CalledProcessError:
    pass  # "Disk quota exceeded" once full: what we want
subprocess.run(["systemctl", "restart", "xcp-agent"], check=True)

row = None
for _ in range(60):
    st, r = r1.call("GET", "/accounts/usage?min=100")
    row = next((x for x in r.get("items", []) if x["id"] == aid), None) if st == 200 else None
    if row:
        break
    time.sleep(2)
check(row is not None and row["disk_share"] >= 100 and row["disk_mb"] == 5 and row["disk_measured_at"], "the customer is over quota for its reseller", str(row))
first = datetime.date.today().replace(day=1).isoformat()
check(row is not None and row["bandwidth_mb"] == 1000 and row["bandwidth_share"] is not None and row["bandwidth_since"] == first, "with this month's traffic", str(row))
st, r = r1.call("GET", "/accounts/usage?min=0")
check(st == 200 and all(x["username"] in ("usc1",) for x in r["items"]), "the reseller sees only its own accounts", str([x["username"] for x in r["items"]]))
st, r = api("GET", "/accounts/usage?min=100")
check(any(x["id"] == aid for x in r["items"]), "and the admin sees it", str([x["username"] for x in r["items"]]))
shares = [max(x["disk_share"] or -1, x["bandwidth_share"] or -1) for x in r["items"]]
check(shares == sorted(shares, reverse=True), "fullest first", str(shares))
st, r = r2.call("GET", "/accounts/usage?min=0")
check(st == 200 and not any(x["id"] == aid for x in r["items"]), "another reseller does not", str(r)[:200])
st, _ = Session().call("GET", "/accounts/usage")
check(st == 401, "nor does anyone signed out", f"{st}")

st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": "usc1"})
wait_job(t["job_id"])
finish()
