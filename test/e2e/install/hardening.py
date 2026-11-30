#!/usr/bin/env python3
"""End-to-end test of country blocking (ADM-SEC-02), the default process
limit and compiler access (ADM-SEC-09), run as root on a server where XCP
is installed. Country rules are checked as loaded (no traffic can come
from another country here); the process limit reaches an account's slice;
a restricted compiler runs only for accounts with the Compilers feature,
and package upgrades would keep it (dpkg-statoverride)."""
import os, stat, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "hardening test password 1234"
TCC = "/usr/bin/tcc"  # a stand-in compiler: none is installed on this server


def sh(*args):
    return subprocess.run(args, capture_output=True, text=True, timeout=60)


def nft():
    return sh("nft", "list", "table", "inet", "xcp").stdout


def wait_for(cond, tries=60):
    for _ in range(tries):
        if cond():
            return True
        time.sleep(1)
    return False


# Country blocking.
st, fw = api("GET", "/server/firewall")
cfg = fw["config"]
st, r = api("PUT", "/server/firewall", dict(cfg, enabled=True, geo={"mode": "block", "countries": ["va", "LI"], "ports": ["22"]}))
check(st == 200 and r["config"]["geo"]["countries"] == ["li", "va"] and r["added_your_ip"] in (True, False), "the admin blocks two countries from SSH", f"{st} {r}")
job = wait_job(r["job_id"])
check(job["status"] == "succeeded", "their lists are fetched", str(job.get("result")))
check(wait_for(lambda: "set geo4" in nft() and "tcp dport 22 ip saddr @geo4 drop" in nft()), "the rule and the networks are loaded", nft()[-800:])
st, fw2 = api("GET", "/server/firewall")
geo = {g["country"]: g for g in fw2["geo"]}
check(set(geo) == {"li", "va"} and geo["li"]["ipv4"] > 0, "the page shows what was fetched", str(fw2["geo"]))
st, r = api("PUT", "/server/firewall", dict(cfg, enabled=True, geo={"mode": "allow", "countries": ["li", "qq"], "ports": ["22"]}))
wait_job(r["job_id"])
check(wait_for(lambda: "@geo4" not in nft(), 20), "allow-only waits while a country's list is missing", nft()[-400:])
for bad in ({"mode": "deny", "countries": ["li"], "ports": []}, {"mode": "block", "countries": [], "ports": []}, {"mode": "block", "countries": ["usa"], "ports": []}):
    st, r = api("PUT", "/server/firewall", dict(cfg, enabled=True, geo=bad))
    check(st == 400, f"refused: {bad}", f"{st} {r}")
st, r = api("PUT", "/server/firewall", cfg)
wait_job(r["job_id"])
check("geo4" not in nft(), "the firewall as it was")

# Accounts: one with the Compilers feature, one without; neither package limits processes.
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("hard1", "hard2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, fls = api("GET", "/feature-lists")
base = fls["items"][0]
flists = {}
for name, extra in (("Hardening with compilers", ["compilers"]), ("Hardening without", [])):
    found = next((x for x in fls["items"] if x["name"] == name), None)
    body = {"name": name, "features": [f for f in base["features"] if f != "compilers"] + extra}
    st, fl = api("PUT", f"/feature-lists/{found['id']}", body) if found else api("POST", "/feature-lists", body)
    flists[name] = fl["id"]
st, pk = api("GET", "/packages")
limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
pkgs = {}
for name, fl in (("Hardening A", flists["Hardening with compilers"]), ("Hardening B", flists["Hardening without"])):
    old = next((p for p in pk["items"] if p["name"] == name), None)
    if old:
        api("DELETE", f"/packages/{old['id']}")
    st, p = api("POST", "/packages", {"name": name, "feature_list_id": fl, "limits": limits})
    pkgs[name] = p["id"]

st, r = api("PUT", "/server/settings", {"values": {"security.max_processes": 64, "security.restrict_compilers": False}})
check(st == 200, "the admin sets 64 processes per account", f"{st} {r}")
ids = {}
for user, pkg in (("hard1", "Hardening A"), ("hard2", "Hardening B")):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": pkgs[pkg], "password": PW})
    wait_job(a["job_id"])
    ids[user] = a["id"]
uid = sh("id", "-u", "hard2").stdout.strip()
slice_ = open("/etc/systemd/system/xcp-u-hard2.slice").read()
check("TasksMax=64" in slice_ and "TasksMax=64" in open(f"/etc/systemd/system/user-{uid}.slice.d/50-xcp.conf").read(), "an account without a package limit gets 64 processes", slice_)
check(sh("systemctl", "show", "-p", "TasksMax", "xcp-u-hard2.slice").stdout.strip() == "TasksMax=64", "systemd enforces it")

# Compilers.
with open(TCC, "w") as f:
    f.write("#!/bin/sh\necho compiled\n")
os.chmod(TCC, 0o755)
st, r = api("PUT", "/server/settings", {"values": {"security.restrict_compilers": True}})
check(st == 200, "the admin restricts compilers", f"{st} {r}")
time.sleep(1)
for _ in range(30):  # the accounts are applied again (group membership)
    if "hard1" in (sh("getent", "group", "xcp-compilers").stdout):
        break
    time.sleep(1)
m = os.stat(TCC)
check(stat.S_IMODE(m.st_mode) == 0o750 and sh("stat", "-c", "%G", TCC).stdout.strip() == "xcp-compilers", "the compiler is root:xcp-compilers 0750", oct(m.st_mode))
check(TCC in sh("dpkg-statoverride", "--list", TCC).stdout, "and package upgrades keep it")
check("hard1" in sh("getent", "group", "xcp-compilers").stdout and "hard2" not in sh("getent", "group", "xcp-compilers").stdout, "only the account with Compilers is in the group", sh("getent", "group", "xcp-compilers").stdout)
check(sh("runuser", "-u", "hard1", "--", TCC).stdout.strip() == "compiled", "it runs for that account")
check(sh("runuser", "-u", "hard2", "--", TCC).returncode != 0, "not for the other")
st, r = api("PUT", "/server/settings", {"values": {"security.restrict_compilers": False, "security.max_processes": 1000}})
check(st == 200 and stat.S_IMODE(os.stat(TCC).st_mode) == 0o755 and TCC not in sh("dpkg-statoverride", "--list").stdout, "off: everyone may run it again")
check(sh("runuser", "-u", "hard2", "--", TCC).stdout.strip() == "compiled", "the other account too")

os.remove(TCC)
for user, aid in ids.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
for pid in pkgs.values():
    api("DELETE", f"/packages/{pid}")
for fid in flists.values():
    api("DELETE", f"/feature-lists/{fid}")
finish()
