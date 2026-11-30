#!/usr/bin/env python3
"""End-to-end test of the web server status page (ADM-WEB-07) and the log
rotation settings (ADM-WEB-08), run as root on a server where XCP is
installed: mod_status answers only xcp-agent, the numbers and the top sites
reach the panel, the rotation files are written and accepted by logrotate,
a forced rotation keeps the site and its logs working, and the defaults come
back at the end."""
import glob, os, stat, subprocess, time, urllib.request, urllib.error

from xcpe2e import Session, admin, as_user, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "webstatus test password 1234"
LR = "/etc/logrotate.d"


def local(path, headers=None):
    req = urllib.request.Request("http://127.0.0.1" + path, headers=headers or {})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


# mod_status is closed to everyone but xcp-agent.
conf = "/etc/apache2/xcp/status.conf"
check(os.path.exists(conf) and stat.S_IMODE(os.stat(conf).st_mode) == 0o600, "status.conf is root only", oct(os.stat(conf).st_mode) if os.path.exists(conf) else "missing")
check(local("/server-status?auto") == 403, "Ubuntu's /server-status is denied", str(local("/server-status?auto")))
check(local("/xcp-server-status?auto") == 403, "XCP's needs the secret", str(local("/xcp-server-status?auto")))
check(local("/xcp-server-status?auto", {"X-XCP-Status": "0" * 32}) == 403, "a wrong secret is refused")

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "wst1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "wst1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, acct = api("POST", "/accounts", {"username": "wst1", "domain": "wst1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(acct["job_id"])
as_user("wst1", "/home/wst1/public_html/big.txt", "x" * 200000)
for _ in range(20):
    st, _ = site("wst1.xcp.test", "/big.txt")
    if st == 200:
        break
    time.sleep(0.5)
for _ in range(10):
    site("wst1.xcp.test", "/big.txt")

st, ws = api("GET", "/server/web/status")
a = ws.get("apache", {})
check(st == 200 and a.get("available") and a["total_accesses"] >= 10 and a["slots"] > 0 and a["busy_workers"] >= 1 and a["mpm"] == "event",
      "the panel reads Apache's status", str(ws)[:400])
st, r = api("GET", "/server/web/status?days=0")
check(st == 400, "0 days is refused", f"{st}")
user = Session()
user.login("wst1", PW)
st, _ = user.call("GET", "/server/web/status")
check(st == 403, "customers cannot see it", f"{st}")

top = []
for _ in range(36):  # xcp-logd counts the traffic once a minute
    st, ws = api("GET", "/server/web/status?days=7")
    top = [s for s in ws["top_sites"] if s["domain"] == "wst1.xcp.test"]
    if top and top[0]["bytes"] >= 2000000:
        break
    time.sleep(5)
check(top and top[0]["bytes"] >= 2000000 and top[0]["username"] == "wst1", "the site is among the top sites", str(ws["top_sites"])[:300])

# Log rotation.
st, before = api("GET", "/server/logs/rotation")
check(st == 200 and before["web"]["frequency"] == "daily" and before["web"]["keep"] == 14, "the rotation has defaults", str(before))
for bad, what in ((dict(before, web=dict(before["web"], frequency="hourly")), "hourly"), (dict(before, ftp=dict(before["ftp"], keep=0)), "keeping nothing"),
                  (dict(before, journal_max_mb=10), "a tiny journal")):
    st, r = api("PUT", "/server/logs/rotation", bad)
    check(st == 400, f"{what} is refused", f"{st} {r}")
new = dict(before, web={"frequency": "weekly", "keep": 20, "compress": True, "max_size_mb": 100},
           mail={"frequency": "daily", "keep": 10, "compress": False, "max_size_mb": 0}, journal_max_mb=800, journal_days=60)
st, r = api("PUT", "/server/logs/rotation", new)
check(st == 200 and r == new, "the admin saves the rotation", f"{st} {r}")
web = open(f"{LR}/xcp-sites").read()
check("\tweekly\n" in web and "rotate 20" in web and "maxsize 100M" in web, "the sites' file has it", web)
mail = open(f"{LR}/xcp-mail").read()
check("/var/log/mail.log\n/var/log/mail.err" in mail and "rotate 10" in mail and "compress" not in mail, "the mail logs have their own file", mail)
check("/var/log/mail.log" not in open(f"{LR}/rsyslog").read(), "and are out of rsyslog's", open(f"{LR}/rsyslog").read())
jd = "/etc/systemd/journald.conf.d/xcp.conf"
check(os.path.exists(jd) and "SystemMaxUse=800M" in open(jd).read() and "MaxRetentionSec=60day" in open(jd).read(), "journald has its limits", open(jd).read() if os.path.exists(jd) else "")
check(subprocess.run(["systemctl", "is-active", "systemd-journald"], capture_output=True, text=True).stdout.strip() == "active", "journald is running")
d = subprocess.run(["logrotate", "-d", "/etc/logrotate.conf"], capture_output=True, text=True)
errs = [l for l in d.stderr.splitlines() if l.startswith("error:")]
check(d.returncode == 0 and not errs, "logrotate accepts the configuration", " | ".join(errs)[-600:])

# A forced rotation keeps the site and its log working.
f = subprocess.run(["logrotate", "-f", f"{LR}/xcp-sites"], capture_output=True, text=True)
check(f.returncode == 0, "the sites' logs rotate", f.stderr[-400:])
check(os.path.exists("/var/log/apache2/xcp/wst1.access.log.1"), "a rotated copy is there", str(glob.glob("/var/log/apache2/xcp/wst1.*")))
time.sleep(2)
st, _ = site("wst1.xcp.test", "/big.txt")
log = "/var/log/apache2/xcp/wst1.access.log"
check(st == 200 and os.path.exists(log) and "big.txt" in open(log).read(), "Apache writes the new log", f"{st}")

st, r = api("PUT", "/server/logs/rotation", before)
check(st == 200 and r == before, "back to the defaults", f"{st} {r}")
check(not os.path.exists(jd), "the journald drop-in is gone")
check("rotate 14" in open(f"{LR}/xcp-sites").read(), "the sites' file is back to 14 days")
st, r = api("GET", "/audit?action=server.logs&limit=5")
check(len(r["items"]) >= 2, "the changes are audited", str(r)[:200])

st, t = api("POST", f"/accounts/{acct['id']}/terminate", {"confirm": "wst1"})
wait_job(t["job_id"])
finish()
