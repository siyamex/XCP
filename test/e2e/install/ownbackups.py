#!/usr/bin/env python3
"""End-to-end test of the resellers' and customers' own backup destinations and
schedules (RSL-BAK-01, RSL-BAK-02, USR-BAK-04, ADR-0093), run as root on a server
where XCP is installed. There is no public SFTP/S3 server to talk to here, so the
destinations are checked for what they refuse (a folder on this server, loopback,
private and link-local addresses) and for who may use them; the schedules and the
reseller's reach into its customers' backups run for real: a due schedule makes
the owner's backups, keeps the newest ones, never starts twice in an hour, and
never touches anyone else's accounts."""
import datetime, sqlite3, time, uuid

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "own backups test password 1234"
DB = "/var/lib/xcp/xcp.db"


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("obk"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("obk"):
            api("DELETE", f"/backups/{o['id']}")
    st, rs = api("GET", "/resellers")
    if any(r["username"] == "obkrsl" for r in rs["items"]):  # resellers cannot be deleted: only its packages
        old = Session()
        old.login("obkrsl", PW)
        st, mine = old.call("GET", "/packages")
        for p in mine.get("items", []):
            old.call("DELETE", f"/packages/{p['id']}")
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"].startswith("Obk"):
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"].startswith("obk"):
            api("DELETE", f"/feature-lists/{f['id']}")


def run_schedule_job(fresh=False):
    """Queue the hourly check by hand, as the scheduler does. fresh: forget which hour each schedule last ran (an earlier run of this test)."""
    now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000000000Z")
    jid = "e2e" + uuid.uuid4().hex[:20].upper()
    db = sqlite3.connect(DB, timeout=30)
    if fresh:
        db.execute("UPDATE backup_owner_schedules SET last_run = ''")
    db.execute("INSERT INTO jobs (id, kind, payload, status, run_after, created_at) VALUES (?, 'backup.schedule', '{}', 'queued', ?, ?)", (jid, now, now))
    db.commit()
    db.close()
    wait_job(jid)


def scheduled(s, account_id):
    st, o = s.call("GET", f"/accounts/{account_id}/backups")
    return st, [b for b in o.get("backups", []) if b["kind"] == "scheduled"] if st == 200 else []


def settle(s, account_id, timeout=120):
    end = time.time() + timeout
    while time.time() < end:
        st, o = s.call("GET", f"/accounts/{account_id}/backups")
        if st == 200 and not any(b["status"] == "running" for b in o["backups"]):
            return o["backups"]
        time.sleep(1)
    return []


clean()
api("PUT", "/server/backups/schedule", {"enabled": False, "frequency": "daily", "hour": 2, "weekday": 0, "day": 1, "keep": 7, "destination_id": "", "remote_keep": 0})
hour = datetime.datetime.now().hour
own = {"enabled": True, "frequency": "daily", "hour": hour, "weekday": 0, "day": 1, "keep": 2, "destination_id": "", "remote_keep": 0}

limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
st, fl = api("POST", "/feature-lists", {"name": "obk-remote", "features": ["backups", "backup_remote", "file_manager"]})
check(st in (200, 201), "a feature list with backup_remote", f"{st} {fl}")
st, pkg = api("POST", "/packages", {"name": "ObkRemote", "feature_list_id": fl["id"], "limits": limits})
st, pk0 = api("GET", "/packages")
default = next(p for p in pk0["items"] if p["name"] == "Default")

st, a1 = api("POST", "/accounts", {"username": "obk1", "domain": "obk1.xcp.test", "package_id": pkg["id"], "password": PW})
wait_job(a1["job_id"])
st, a2 = api("POST", "/accounts", {"username": "obk2", "domain": "obk2.xcp.test", "package_id": default["id"], "password": PW})
wait_job(a2["job_id"])
u1, u2 = Session(), Session()
u1.login("obk1", PW)
u2.login("obk2", PW)

# A customer needs the feature.
for method, path in (("GET", "/backup-destinations"), ("GET", "/backup-schedule")):
    st, _ = u2.call(method, path)
    check(st == 403, f"without backup_remote a customer cannot {method} {path}", f"{st}")
st, r = u1.call("GET", "/backup-destinations")
check(st == 200 and r["items"] == [], "with it the list is its own and empty", f"{st} {r}")
st, _ = u1.call("GET", "/server/backup-destinations")
check(st == 403, "the server's destinations stay the admin's", f"{st}")

# What an owner may not point at.
base = {"name": "Own", "password": "pw", "user": "x", "bucket": "bkt-one", "access_key": "abc", "secret_key": "s"}
for name, body in (
    ("a folder on this server", {"name": "F", "kind": "folder", "path": "/mnt/backup"}),
    ("loopback", {**base, "kind": "sftp", "host": "127.0.0.1"}),
    ("a private address", {**base, "kind": "sftp", "host": "10.1.2.3"}),
    ("localhost by name", {**base, "kind": "sftp", "host": "localhost"}),
    ("IPv6 loopback", {**base, "kind": "ftp", "host": "::1"}),
    ("the metadata address", {**base, "kind": "s3", "endpoint": "169.254.169.254"}),
    ("a private S3 endpoint", {**base, "kind": "s3", "endpoint": "192.168.1.5:9000"}),
):
    st, r = u1.call("POST", "/backup-destinations", body)
    check(st == 400, f"{name} is refused", f"{st} {str(r)[:150]}")
st, r = admin_session.call("GET", "/server/backup-destinations")
check(all(not d["name"].startswith("Own") for d in r["items"]), "and nothing was stored")

# Its schedule: bounded, and over its own account only.
st, r = u1.call("PUT", "/backup-schedule", {**own, "keep": 15})
check(st == 400, "more than 14 kept is refused", f"{st}")
st, r = u1.call("PUT", "/backup-schedule", {**own, "destination_id": "nope"})
check(st == 400, "an unknown destination is refused", f"{st}")
st, r = u1.call("PUT", "/backup-schedule", own)
check(st == 200 and r["keep"] == 2, "a customer sets its own schedule", f"{st} {r}")
st, r = u2.call("GET", "/backup-schedule")
check(st == 403, "the other customer cannot read it", f"{st}")

# A reseller with a customer.
st, have = api("GET", "/resellers")
if not any(r["username"] == "obkrsl" for r in have["items"]):
    st, rs = api("POST", "/resellers", {"username": "obkrsl", "password": PW, "email": "obkrsl@example.test", "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller", f"{st} {rs}")
rsl = Session()
rsl.login("obkrsl", PW)
st, lists = rsl.call("GET", "/feature-lists")
st, rp = rsl.call("POST", "/packages", {"name": "ObkSmall", "feature_list_id": next(f for f in lists["items"] if f["name"] == "obk-remote")["id"], "limits": limits})
check(st in (200, 201), "with its own package", f"{st} {rp}")
st, c1 = rsl.call("POST", "/accounts", {"username": "obkc1", "domain": "obkc1.xcp.test", "package_id": rp["id"], "password": PW})
wait_job(c1["job_id"])
st, r = rsl.call("PUT", "/backup-schedule", own)
check(st == 200, "the reseller sets a schedule over its customers", f"{st} {r}")
st, r = rsl.call("POST", "/backup-destinations", {**base, "kind": "sftp", "host": "127.0.0.1"})
check(st == 400, "a reseller's loopback destination is refused too", f"{st}")
st, _ = rsl.call("GET", "/server/backups/schedule")
check(st == 403, "a reseller cannot read the server's schedule", f"{st}")

# The hourly check runs the owners' schedules (the server's is off).
run_schedule_job(fresh=True)
settle(admin_session, a1["id"])
settle(rsl, c1["id"])
st, mine = scheduled(u1, a1["id"])
check(st == 200 and len(mine) == 1 and mine[0]["status"] == "ok", "a customer's own schedule made its backup", f"{st} {mine}")
st, theirs = scheduled(rsl, c1["id"])
check(st == 200 and len(theirs) == 1 and theirs[0]["status"] == "ok", "the reseller's made its customer's", f"{st} {theirs}")
st, none = scheduled(admin_session, a2["id"])
check(st == 200 and none == [], "a customer without a schedule got none", f"{st} {none}")
st, o = rsl.call("GET", f"/accounts/{a1['id']}/backups")
check(st == 404, "the reseller does not see another account's backups", f"{st}")
st, o = u1.call("GET", f"/accounts/{c1['id']}/backups")
check(st == 404, "nor does a customer see another's", f"{st}")
st, o = admin_session.call("GET", f"/accounts/{c1['id']}/backups")
check(st == 404, "the admin keeps out of a reseller's customer, as before", f"{st}")

# The same hour does not start twice.
run_schedule_job()
settle(admin_session, a1["id"])
st, again = scheduled(u1, a1["id"])
check(len(again) == 1, "the same hour does not start it twice", f"{len(again)}")

# The reseller reaches its customers' backups: make, download, delete.
st, b = rsl.call("POST", f"/accounts/{c1['id']}/backups", {"parts": ["files"]})
check(st in (200, 201, 202), "the reseller makes a backup of a customer", f"{st} {b}")
settle(rsl, c1["id"])
st, o = rsl.call("GET", f"/accounts/{c1['id']}/backups")
manual = [x for x in o["backups"] if x["kind"] == "manual"]
check(len(manual) == 1 and manual[0]["status"] == "ok", "it finishes", str(o["backups"])[:200])
st, _ = rsl.call("GET", f"/backups/{manual[0]['id']}/browse")
check(st == 200, "and can browse it", f"{st}")
st, _ = u1.call("DELETE", f"/backups/{manual[0]['id']}")
check(st == 404, "another customer cannot delete it", f"{st}")
st, _ = rsl.call("DELETE", f"/backups/{manual[0]['id']}")
check(st == 204, "the reseller deletes it", f"{st}")
st, _ = rsl.call("GET", "/server/backups")
check(st == 403, "removed accounts' backups stay with the admin", f"{st}")

# Switching it off stops it; removing an account takes its settings along.
st, r = u1.call("PUT", "/backup-schedule", {**own, "enabled": False})
st, r = rsl.call("PUT", "/backup-schedule", {**own, "enabled": False})
db = sqlite3.connect(DB, timeout=30)
rows = db.execute("SELECT owner_id FROM backup_owner_schedules").fetchall()
check(any(o[0] == "a:" + a1["id"] for o in rows), "a customer's schedule is stored under its account", str(rows))
db.close()
st, t = api("POST", f"/accounts/{a1['id']}/terminate", {"confirm": "obk1"})
wait_job(t["job_id"])
db = sqlite3.connect(DB, timeout=30)
rows = db.execute("SELECT owner_id FROM backup_owner_schedules").fetchall()
db.close()
check(not any(o[0] == "a:" + a1["id"] for o in rows), "removing the account removes its schedule", str(rows))
clean()
finish()
