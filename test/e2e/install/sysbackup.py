#!/usr/bin/env python3
"""End-to-end test of system backups (ADM-BAK-05) and the backup report
(ADM-BAK-06), run as root on a server where XCP is installed: a system
backup holds a working copy of the panel's database and the configuration,
is root-only, downloads only for an admin who confirmed the password, and
the report lists each account."""
import os, sqlite3, stat, subprocess, tempfile, urllib.request

from xcpe2e import API, ADMIN_PASSWORD, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
DIR = "/var/backups/xcp/xcp"

st, b = api("POST", "/server/backups/system")
check(st == 202 and b["status"] == "running", "the admin starts a system backup", f"{st} {b}")
j = wait_job(b["job_id"])
check(j["status"] == "succeeded", "it finishes", str(j)[:400])
st, r = api("GET", "/server/backups/system")
sb = next(x for x in r["items"] if x["id"] == b["id"])
check(sb["status"] == "ok" and sb["file"].startswith("xcp-") and sb["files"] > 20 and sb["size"] > 0, "it is listed", str(sb))
path = os.path.join(DIR, sb["file"])
mode = stat.S_IMODE(os.stat(path).st_mode)
check(mode == 0o600 and os.stat(path).st_uid == 0 and stat.S_IMODE(os.stat(DIR).st_mode) == 0o700, "root-only on disk", oct(mode))
check(not os.path.exists("/var/lib/xcp/backup-snapshot.db"), "the database copy is not left behind")

names = subprocess.run(["tar", "--zstd", "-tf", path], capture_output=True, text=True, check=True).stdout.split("\n")
for want in ("panel/xcp.db", "config/etc/xcp/xcp.toml", "config/etc/xcp/secrets/", "config/etc/apache2/sites-available/xcp.conf", "config/etc/dovecot/dovecot.conf", "manifest.json"):
    check(any(n == want or n.startswith(want) for n in names), f"it holds {want}")
check(not any(n.startswith("config/var/backups") or n.startswith("config/home") for n in names), "but no backups or homes")
tmp = tempfile.mkdtemp()
subprocess.run(["tar", "--zstd", "-xf", path, "-C", tmp, "panel/xcp.db"], check=True)
con = sqlite3.connect(os.path.join(tmp, "panel/xcp.db"))
n = con.execute("SELECT COUNT(*) FROM logins").fetchone()[0]
ok = con.execute("PRAGMA integrity_check").fetchone()[0]
con.close()
check(n >= 1 and ok == "ok", "the database copy opens and is whole", f"{n} {ok}")

# Download: an admin with a fresh password confirmation only.
old = Session()
old.login("e2etest", ADMIN_PASSWORD)
st, _ = old.call("POST", "/me/reauth", {"password": ADMIN_PASSWORD})
req = urllib.request.Request(API + f"/server/backups/system/{b['id']}/download")
opener = old.opener
with opener.open(req) as resp:
    data = resp.read()
check(len(data) == sb["size"] and resp.headers.get("Content-Disposition", "").endswith(sb["file"] + '"'), "the admin downloads it", f"{len(data)}")
user = Session()
st, _ = user.call("GET", f"/server/backups/system/{b['id']}/download")
check(st == 401, "signed out, nothing", f"{st}")

st, rep = api("GET", "/server/backups/report")
check(st == 200 and rep["system"] and rep["system"]["id"] == b["id"] and isinstance(rep["accounts"], list) and rep["ok"] + rep["never"] + rep["problems"] == len(rep["accounts"]),
      "the report shows the system backup and every account", str(rep)[:300])

st, _ = api("DELETE", f"/server/backups/system/{b['id']}")
check(st == 204 and not os.path.exists(path), "the admin deletes it", f"{st}")
st, a = api("GET", "/audit?action=backup.system&limit=10")
check({"backup.system.create", "backup.system.download", "backup.system.delete"} <= {e["action"] for e in a["items"]}, "audited", str([e["action"] for e in a["items"]]))
finish()
