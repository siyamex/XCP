#!/usr/bin/env python3
"""End-to-end test of resource use per account (ADM-SVC-06, USR-DASH-09,
ADR-0073), run as root on a server where XCP is installed: a script that
burns CPU in the account's slice shows up in the account's figures after two
samples, memory and processes are read, the admin's overview lists the
account with its package limit, a customer sees their own figures only, a
sub-user needs the stats area, and customers cannot read the server's."""
import subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "resource use test password 1234"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("ru1", "ru2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ru1", "domain": "ru1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("ru1", PW)

# Nothing has been read for the account yet (or only idle figures): the call works.
st, s = owner.call("GET", f"/accounts/{A1}/resources?range=day")
check(st == 200 and s["range"] == "day" and isinstance(s["points"], list), "a new account has a series", f"{st} {str(s)[:200]}")

# Take a first sample, run a CPU burner in the account's slice for 12 seconds, take a second.
st, r = api("POST", "/server/resources/sample")
check(st == 200, "an admin can take a sample now", f"{st} {r}")
st, probe = api("GET", "/server/resources?minutes=60")
if st == 200 and not probe.get("available"):
    # A container or runner whose cgroups give no per-account accounting: the feature says so and there is nothing to measure.
    print("SKIP the server has no per-account resource accounting here (cgroup v2 controllers are not delegated)")
    clean()
    finish()
burner = subprocess.Popen([
    "systemd-run", "--quiet", "--wait", "--collect", "--slice=xcp-u-ru1.slice", "--uid=ru1",
    "sh", "-c", "end=$(( $(date +%s) + 12 )); while [ $(date +%s) -lt $end ]; do :; done",
])
time.sleep(13)
burner.wait(timeout=30)
st, r = api("POST", "/server/resources/sample")
check(st == 200 and r["accounts"] >= 1, "and a second", f"{st} {r}")

st, s = owner.call("GET", f"/accounts/{A1}/resources?range=hour")
pts = s.get("points", [])
rated = [p for p in pts if p["cpu_percent"] >= 0]
check(st == 200 and len(pts) >= 2, "the owner's series has two points", f"{st} {str(s)[:300]}")
# A container may not give the account slices a CPU controller: then nothing is measured, and says so.
CPU = s["measured"]["cpu"]
if CPU:
    check(bool(rated), "with a rate", f"{st} {str(s)[:300]}")
    check(s["totals"]["cpu_seconds"] >= 5, "the burner's CPU time is in the totals", str(s.get("totals")))
    check(max(p["cpu_percent"] for p in rated) > 1, "and as a rate", str([p["cpu_percent"] for p in rated]))
else:
    print("SKIP CPU is not measured here (no cpu controller for the account slices)")
check(s["limits"]["cpu_percent"] is None or s["limits"]["cpu_percent"] > 0, "the package's limits are drawn", str(s.get("limits")))
for rng in ("day", "week"):
    st, s2 = owner.call("GET", f"/accounts/{A1}/resources?range={rng}")
    check(st == 200 and s2["points"], f"{rng} works", f"{st}")
st, bad = owner.call("GET", f"/accounts/{A1}/resources?range=year")
check(st == 400, "a bad range is refused", f"{st}")

# The admin sees the account in the overview.
st, ov = api("GET", "/server/resources?minutes=60")
row = next((x for x in ov.get("rows", []) if x["username"] == "ru1"), None)
check(st == 200 and ov["available"] and row is not None, "the overview lists the account", f"{st} {str(ov)[:300]}")
check(row and (row["cpu_percent"] > 0 or not CPU), "with its CPU", str(row))
st, r = api("GET", "/server/resources?minutes=2")
check(st == 400, "an overview of a too short time is refused", f"{st}")

# Customers see only their own, and not the server's.
st, o2 = api("POST", "/accounts", {"username": "ru2", "domain": "ru2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("ru2", PW)
st, r = other.call("GET", f"/accounts/{A1}/resources")
check(st in (403, 404), "another account's owner cannot read it", f"{st}")
for path in ("/server/resources", "/server/resources/sample"):
    st, r = owner.call("POST" if path.endswith("sample") else "GET", path)
    check(st == 403, f"a customer cannot use {path}", f"{st}")

# A sub-user needs the stats area.
for name, perm, want in (("viewer", "stats", 200), ("mailer", "email", 403)):
    owner.call("POST", f"/accounts/{A1}/team", {"name": name, "password": PW, "permissions": [perm]})
    s = Session()
    s.login(f"ru1.{name}", PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("GET", f"/accounts/{A1}/resources")
    check(st == want, f"{name} ({perm}) reads the figures: {want}", f"{st}")

clean()
finish()
