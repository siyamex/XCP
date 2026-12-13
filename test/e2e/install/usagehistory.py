#!/usr/bin/env python3
"""End-to-end test of disk and traffic history per account (RSL-USE-02,
ADR-0079), run as root on a server where XCP is installed: the disk use of an
account is recorded for today and follows what is written to its home, the
reseller sees the history of its own customers and not another's, the account
sees its own, a sub-user needs the stats area, days are bounded."""
import datetime, subprocess, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "usage history test password 1234"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("uh1", "uh2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


def today_bytes(sess, aid):
    st, h = sess.call("GET", f"/accounts/{aid}/usage-history?days=3")
    return st, h, (h["items"][-1]["disk_bytes"] if st == 200 else None)


clean()
st, fl = api("GET", "/feature-lists")
flist = fl["items"][0]["id"]
st, rs = api("GET", "/resellers")
have = {r["username"]: r for r in rs["items"]}
for name in ("uhres", "uhres2"):
    if name not in have:
        limits = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": f"{name}@example.test", "limits": limits})
        check(st == 201, f"reseller {name} created", f"{st} {str(r)[:200]}")
res1, res2 = Session(), Session()
res1.login("uhres", PW)
res2.login("uhres2", PW)
for s in (res1, res2):
    st, pk = s.call("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "UH plan":
            s.call("DELETE", f"/packages/{p['id']}")
st, p1 = res1.call("POST", "/packages", {"name": "UH plan", "feature_list_id": flist, "limits": {"disk_mb": 2048, "bandwidth_mb": 10240, "shell": "none"}})
check(st == 201, "the reseller has a package", f"{st} {p1}")
st, a = res1.call("POST", "/accounts", {"username": "uh1", "domain": "uh1.xcp.test", "package_id": p1["id"], "password": PW})
wait_job(a["job_id"])
A1 = a["id"]

# The agent keeps a disk measure for 15 minutes; a restart makes it measure again, so the file below is seen.
subprocess.run(["systemctl", "restart", "xcp-agent"], check=False)
time.sleep(3)
# Some bytes in the home, then ask for a recording until the agent has measured.
as_user("uh1", "/home/uh1/public_html/big.bin", "x" * 3_000_000)
got = None
for _ in range(60):
    api("POST", "/server/resources/sample")
    st, h, b = today_bytes(res1, A1)
    if b is not None and b >= 3_000_000:
        got = h
        break
    time.sleep(2)
check(got is not None, "today's disk use is recorded and includes what was written", str(h)[-500:] if "h" in dir() else "")
if got:
    check(len(got["items"]) == 3 and got["items"][-1]["day"] == datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d"), "the series ends today", str(got["items"])[:200])
    check(got["disk_mb"] == 2048 and got["bandwidth_mb"] == 10240 and got["username"] == "uh1", "with the package's limits", str(got)[:200])
    check(got["items"][0]["disk_bytes"] is None, "and days without a measure are null")

st, h30 = res1.call("GET", f"/accounts/{A1}/usage-history")
check(st == 200 and len(h30["items"]) == 30, "thirty days by default", f"{st}")
st, hy = admin_session.call("GET", f"/accounts/{A1}/usage-history?days=366")
check(st == 200 and len(hy["items"]) == 366, "the admin reads a year", f"{st}")
for d in ("0", "367", "abc"):
    st, r = admin_session.call("GET", f"/accounts/{A1}/usage-history?days={d}")
    check(st == 400 if d != "0" else st == 200, f"days={d}", f"{st}")

# Access.
st, r = res2.call("GET", f"/accounts/{A1}/usage-history")
check(st in (403, 404), "another reseller cannot read it", f"{st}")
owner = Session()
owner.login("uh1", PW)
st, r = owner.call("GET", f"/accounts/{A1}/usage-history")
check(st == 200, "the account reads its own", f"{st}")
st, o2 = res2.call("POST", "/packages", {"name": "UH plan", "feature_list_id": flist, "limits": {"disk_mb": 100, "shell": "none"}})
st, a2 = res2.call("POST", "/accounts", {"username": "uh2", "domain": "uh2.xcp.test", "package_id": o2["id"], "password": PW})
wait_job(a2["job_id"])
other = Session()
other.login("uh2", PW)
st, r = other.call("GET", f"/accounts/{A1}/usage-history")
check(st in (403, 404), "another account cannot", f"{st}")
for name, perm, want in (("viewer", "stats", 200), ("mailer", "email", 403)):
    owner.call("POST", f"/accounts/{A1}/team", {"name": name, "password": PW, "permissions": [perm]})
    s = Session()
    s.login(f"uh1.{name}", PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("GET", f"/accounts/{A1}/usage-history")
    check(st == want, f"{name} ({perm}) reads it: {want}", f"{st}")

clean()
for s in (res1, res2):
    st, pk = s.call("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "UH plan":
            s.call("DELETE", f"/packages/{p['id']}")
finish()
