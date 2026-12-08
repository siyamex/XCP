#!/usr/bin/env python3
"""End-to-end test that the cron jobs of an account with a jailed shell run in the
same jail as its SSH sessions (ADR-0095), run as root on a server where XCP is
installed: the job sees only its own home, a short passwd, no shadow and a read-only
system; an account with another shell runs as before. Takes about two minutes."""
import os, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "cron jail test password 1234"


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("cj"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("cj"):
            api("DELETE", f"/backups/{o['id']}")
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "CronJail":
            api("DELETE", f"/packages/{p['id']}")


clean()
probe = subprocess.run(["runuser", "-u", "nobody", "--", "/usr/bin/bwrap", "--ro-bind", "/", "/", "--unshare-pid", "--proc", "/proc", "true"], capture_output=True, text=True)
st, pk = api("GET", "/packages")
base = next(p for p in pk["items"] if p["name"] == "Default")
st, jp = api("POST", "/packages", {"name": "CronJail", "feature_list_id": base["feature_list_id"], "limits": dict(base["limits"], shell="jailed")})
check(st in (200, 201), "a package with a jailed shell", f"{st} {jp}")
accts = {}
for name, pkg in (("cj1", jp["id"]), ("cj2", base["id"])):
    st, a = api("POST", "/accounts", {"username": name, "domain": f"{name}.xcp.test", "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    accts[name] = a["id"]
shells = {u: subprocess.run(["getent", "passwd", u], capture_output=True, text=True).stdout.strip().split(":")[-1] for u in accts}
check(shells["cj1"] == "/usr/sbin/xcp-jailsh" and shells["cj2"] != "/usr/sbin/xcp-jailsh", "only the jailed package gets the jail shell", str(shells))

script = 'echo "$(ls /home | paste -sd, -)|$(wc -l < /etc/passwd)|$(test -e /etc/shadow && echo shadow || echo no-shadow)|$(touch /usr/x 2>/dev/null && echo usr-writable || echo usr-ro)" > ~/jail.txt'
sessions = {}
for name in accts:
    s = Session()
    s.login(name, PW)
    st, j = s.call("POST", f"/accounts/{accts[name]}/cron", {"schedule": "* * * * *", "command": script, "email": ""})
    check(st == 202 and wait_job(j["job_id"])["status"] == "succeeded", f"{name}: a cron job that looks around", f"{st} {j}")
    sessions[name] = s

for _ in range(80):
    if all(os.path.exists(f"/home/{u}/jail.txt") and os.path.getsize(f"/home/{u}/jail.txt") > 0 for u in accts):
        break
    time.sleep(1)
out = {u: open(f"/home/{u}/jail.txt").read().strip() if os.path.exists(f"/home/{u}/jail.txt") else "" for u in accts}
parts = out["cj2"].split("|")
check(len(parts) == 4 and "cj1" in parts[0] and parts[2] == "shadow", "a job of an account that is not jailed sees the server as before", out["cj2"])
if probe.returncode != 0:
    print("note: bubblewrap cannot make namespaces here (" + probe.stderr.strip()[:120] + "); the jailed job is not tried")
else:
    check(out["cj1"] == "cj1|3|no-shadow|usr-ro", "a jailed account's job sees only its own home, a short passwd, no shadow and a read-only system", out["cj1"])
    st, o = sessions["cj1"].call("GET", f"/accounts/{accts['cj1']}/cron")
    check(o["jobs"][0]["last_run"] and o["jobs"][0]["last_run"]["exit_code"] == 0, "and the run is reported as usual", str(o["jobs"][0]["last_run"]))
clean()
finish()
