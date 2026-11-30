#!/usr/bin/env python3
"""End-to-end test of the I/O limit of packages (ADM-PKG-03), run as root on
a server where XCP is installed: a package's MB/s reaches the account's
slice and its login sessions' drop-in, systemd takes it, and a write in the
account's slice is held to it."""
import os, subprocess, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "io limits test password 1234"

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "io1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "io1"})
        wait_job(t["job_id"])
st, fls = api("GET", "/feature-lists")
st, pk = api("GET", "/packages")
old = next((p for p in pk["items"] if p["name"] == "IO limited"), None)
if old:
    api("DELETE", f"/packages/{old['id']}")
limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes")}
limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False, "io_mbps": 20})
st, p = api("POST", "/packages", {"name": "IO limited", "feature_list_id": fls["items"][0]["id"], "limits": limits})
check(st == 201, "a package with 20 MB/s of disk I/O", f"{st} {p}")
st, a = api("POST", "/accounts", {"username": "io1", "domain": "io1.xcp.test", "package_id": p["id"], "password": PW})
wait_job(a["job_id"])
uid = subprocess.run(["id", "-u", "io1"], capture_output=True, text=True).stdout.strip()
slice_ = open("/etc/systemd/system/xcp-u-io1.slice").read()
check("IOWriteBandwidthMax=/home 20M" in slice_ and "IOReadBandwidthMax=/home 20M" in slice_, "the slice has the limit", slice_)
check("IOWriteBandwidthMax=/home 20M" in open(f"/etc/systemd/system/user-{uid}.slice.d/50-xcp.conf").read(), "and the login sessions")
shown = subprocess.run(["systemctl", "show", "-p", "IOWriteBandwidthMax", "xcp-u-io1.slice"], capture_output=True, text=True).stdout.strip()
check("20000000" in shown, "systemd takes it", shown)

# 100 MB written straight to disk in the slice takes about 5 s at 20 MB/s.
target = "/home/io1/io-test"
start = time.monotonic()
r = subprocess.run(["systemd-run", "--wait", "--quiet", "--slice=xcp-u-io1.slice", "--uid=io1", "--",
                    "dd", "if=/dev/zero", f"of={target}", "bs=1M", "count=100", "oflag=direct"], capture_output=True, text=True, timeout=120)
took = time.monotonic() - start
cg = subprocess.run(["systemctl", "show", "-p", "ControlGroup", "--value", "xcp-u-io1.slice"], capture_output=True, text=True).stdout.strip()
io_ctl = any(os.path.exists(root + cg + "/io.max") for root in ("/sys/fs/cgroup", "/sys/fs/cgroup/unified"))
if io_ctl:
    check(r.returncode == 0 and took > 3.5, "a write is held to the limit", f"{took:.1f} s {r.stderr[-200:]}")
else:
    print(f"SKIP the cgroup io controller is off on this kernel ({took:.1f} s)")
if os.path.exists(target):
    os.remove(target)

st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "io1"})
wait_job(t["job_id"])
api("DELETE", f"/packages/{p['id']}")
finish()
