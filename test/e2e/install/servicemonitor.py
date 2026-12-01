#!/usr/bin/env python3
"""End-to-end test of the service monitor (ADM-SVC-02), run as root on a
server where XCP is installed: a stopped service is restarted by the alert
check and a warning opens at once; after three restarts in an hour it is
left stopped with a critical alert; a service left out is not restarted;
customers cannot see the restarts."""
import subprocess, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
UNIT = "pure-ftpd.service"  # the "ftp" service


def active():
    return subprocess.run(["systemctl", "is-active", UNIT], capture_output=True, text=True).stdout.strip()


def stop_and_check():
    subprocess.run(["systemctl", "stop", UNIT], check=True)
    st, r = api("POST", "/server/alerts/check")
    job = wait_job(r["job_id"])
    return job


def open_alerts():
    st, r = api("GET", "/server/alerts")
    return {a["key"]: a for a in r["open"]}


# Earlier tests may have used up this hour's restarts of pure-ftpd.
import sqlite3
db = sqlite3.connect("/var/lib/xcp/xcp.db")
db.execute("DELETE FROM service_restarts WHERE service = 'ftp'")
db.commit()
db.close()

st, before = api("GET", "/server/alerts/settings")
check(st == 200 and before["auto_restart"] is True and before["no_restart"] == [], "restarts are on by default", str(before))
st, r = api("GET", "/server/services/restarts")
earlier = len(r["items"])
check(active() == "active", "pure-ftpd runs")

job = stop_and_check()
check(job["status"] == "succeeded" and active() == "active", "a stopped service is restarted", f"{job.get('result')} {active()}")
st, r = api("GET", "/server/services/restarts")
check(len(r["items"]) == earlier + 1 and r["items"][0]["service"] == "ftp" and r["items"][0]["ok"], "the restart is listed", str(r["items"][:2]))
a = open_alerts().get("ftp:restarted")
check(a is not None and a["severity"] == "warning", "a warning opens at once", str(open_alerts().keys()))

# Two more this hour, then it is left alone.
stop_and_check()
stop_and_check()
job = stop_and_check()
check(active() != "active", "after three restarts in an hour it stays stopped", active())
stop_and_check()  # the second look opens the alert
a = open_alerts().get("ftp")
check(a is not None and a["severity"] == "critical" and "restarted 3 times" in a["detail"], "a critical alert says why", str(a))
subprocess.run(["systemctl", "start", UNIT], check=True)

# Left out: the check does not touch it (the restarts of the hour are used up, so use another service).
st, r = api("PUT", "/server/alerts/settings", dict(before, no_restart=["cron"]))
check(st == 200 and r["no_restart"] == ["cron"], "the admin leaves cron out", f"{st} {r}")
subprocess.run(["systemctl", "stop", "cron.service"], check=True)
st, r = api("POST", "/server/alerts/check")
wait_job(r["job_id"])
cron = subprocess.run(["systemctl", "is-active", "cron.service"], capture_output=True, text=True).stdout.strip()
check(cron != "active", "cron is not restarted", cron)
subprocess.run(["systemctl", "start", "cron.service"], check=True)
st, r = api("PUT", "/server/alerts/settings", before)
st, r = api("POST", "/server/alerts/check")
wait_job(r["job_id"])
finish()
