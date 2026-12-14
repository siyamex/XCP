#!/usr/bin/env python3
"""End-to-end test of the MariaDB upgrade wizard (ADM-DB-05, ADR-0114), run as root on a server where XCP is installed.
The plan shows the versions, the data and the free space; the wrong confirmation is refused; an upgrade dumps
everything to a root-only file that is checked, runs mariadb-upgrade and leaves MariaDB answering with the data it had;
a second start while one runs is refused; the start and the end are in the audit log. On the test servers the package
sources offer nothing newer, so the package step is not run here (the unit tests cover it)."""
import gzip, os, sqlite3, stat, subprocess, time

from xcpe2e import Session, admin, check, finish

s = admin()
api = s.call
DIR = "/var/backups/xcp-mariadb-upgrade"
DB = "upgtest_probe"


def sql(q):
    return subprocess.run(["mariadb", "-N", "-B", "-e", q], capture_output=True, text=True)


def clean():
    sql(f"DROP DATABASE IF EXISTS {DB}")
    if os.path.isdir(DIR):
        for f in os.listdir(DIR):
            if f.startswith("all-databases-"):
                os.remove(os.path.join(DIR, f))


clean()
try:
    sql(f"CREATE DATABASE {DB}")
    sql(f"CREATE TABLE {DB}.t (a INT, b VARCHAR(40)); INSERT INTO {DB}.t VALUES (1, 'before the upgrade'), (2, 'also before')")
    st, p = api("GET", "/server/mysql/upgrade")
    check(st == 200 and p["installed"] and p["ready"] and p["backup_dir"] == DIR and p["data_mb"] >= 0 and p["free_mb"] > 0 and not p["running"], "the plan shows the versions, the data and the free space", f"{st} {p}")
    check(p["candidate"] != "" and p["available"] is False, "the sources offer nothing newer here", f"{p}")
    st, r = Session().call("GET", "/server/mysql/upgrade")
    check(st in (401, 403), "it needs a sign-in", f"{st}")
    for bad in ("", "yes", "UPGRADE", "upgrade "):
        st, r = api("POST", "/server/mysql/upgrade", {"confirm": bad})
        check(st == 400, f"'{bad}' does not confirm", f"{st}")
    check(not os.path.isdir(DIR) or not [f for f in os.listdir(DIR) if f.startswith("all-databases-")], "a refused start makes no dump", "")

    st, r = api("POST", "/server/mysql/upgrade", {"confirm": "upgrade"})
    check(st == 202 and r["job_id"], "an upgrade is started", f"{st} {r}")
    job = r["job_id"]
    st2, r2 = api("POST", "/server/mysql/upgrade", {"confirm": "upgrade"})
    check(st2 == 409, "a second start while it runs is refused", f"{st2} {r2}")
    j = s.wait_job(job)
    check(j["status"] == "succeeded", "the job succeeds", f"{j}")
    res = j.get("result") or {}
    check(res.get("from") and res.get("from") == res.get("to") and res.get("packages_upgraded") is False and "mariadb-upgrade" in res.get("output", ""), "mariadb-upgrade ran and no package was touched", f"{res}")

    name = res.get("backup", "")
    path = os.path.join(DIR, name)
    check(name.startswith("all-databases-") and os.path.isfile(path), "the dump is in the dump folder", f"{name}")
    check(stat.S_IMODE(os.stat(DIR).st_mode) == 0o700 and stat.S_IMODE(os.stat(path).st_mode) == 0o600 and os.stat(path).st_uid == 0, "readable by root only", f"{oct(os.stat(DIR).st_mode)} {oct(os.stat(path).st_mode)}")
    text = gzip.open(path, "rt", errors="replace").read()
    check("before the upgrade" in text and "-- Dump completed" in text.rstrip().splitlines()[-1], "it holds the data and is complete", "")
    check("CREATE USER" in text or "mysql.user" in text or "`mysql`" in text, "it holds the system tables, so the users", "")

    rows = sql(f"SELECT COUNT(*) FROM {DB}.t").stdout.strip()
    check(rows == "2", "the data is still there", rows)
    st, p = api("GET", "/server/mysql/upgrade")
    check(st == 200 and p["installed"] == res["to"] and p["last"]["status"] == "succeeded" and any(d["name"] == name for d in p["dumps"]) and not p["running"], "the plan shows the last upgrade and the dump", f"{p}")
    st, r = api("GET", "/server/mysql/settings")
    check(st == 200, "the panel's MariaDB calls work again", f"{st}")

    db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
    n = {a: db.execute("SELECT COUNT(*) FROM audit_events WHERE action = ?", (a,)).fetchone()[0] for a in ("mariadb.upgrade.start", "mariadb.upgrade.end")}
    db.close()
    check(n["mariadb.upgrade.start"] >= 1 and n["mariadb.upgrade.end"] >= 1, "the start and the end are in the audit log", f"{n}")

    # Dumps are kept few: after four upgrades only three remain.
    for _ in range(3):
        time.sleep(1.1)
        st, r = api("POST", "/server/mysql/upgrade", {"confirm": "upgrade"})
        s.wait_job(r["job_id"])
    kept = [f for f in os.listdir(DIR) if f.startswith("all-databases-")]
    check(len(kept) == 3, "only the newest three dumps are kept", f"{kept}")
finally:
    clean()
finish()
