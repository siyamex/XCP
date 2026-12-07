#!/usr/bin/env python3
"""End-to-end test of the MariaDB process list, killing and the slow query
log (ADM-DB-03, ADR-0077), run as root on a server where XCP is installed:
a long query of an account's database user is listed with its account, ending
the query keeps the connection, ending the connection removes it, the
server's own connections cannot be ended, the slow log shows a slow query with
its account once the log is on, kills are audited, and only admins can use
any of it."""
import os, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "db process test password 1234"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "dp1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "dp1"})
            wait_job(t["job_id"])


def start(query):
    """A client of the account's database user running a query; returns the process."""
    return subprocess.Popen(["mariadb", "-N", "-B", "-u", "dp1_app", "-e", query, "dp1_shop"], env=dict(os.environ, MYSQL_PWD=PW),
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def mine(procs, **kw):
    return [p for p in procs if p["user"] == "dp1_app" and all(p.get(k) == v for k, v in kw.items())]


def until(fn, seconds=20):
    for _ in range(seconds * 2):
        r = fn()
        if r:
            return r
        time.sleep(0.5)
    return None


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "dp1", "domain": "dp1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("dp1", PW)
st, w = owner.call("POST", f"/accounts/{A1}/database-wizard", {"database": "shop", "user": "app", "password": PW})
wait_job(w["job_id"])

# The slow query log first: switching it on restarts MariaDB.
st, r = api("PUT", "/server/mysql/settings", {"preset": "", "custom": {"slow_query_log": 1, "long_query_time": 1}})
check(st == 200, "the slow query log is switched on", f"{st} {r}")
st, sl = api("GET", "/server/mysql/slow-log")
check(st == 200 and sl["enabled"] and sl["long_query_time"] == 1 and sl["file"], "the panel says so", str(sl)[:200])
p = start("SELECT SLEEP(2), 'findme-slow'")
p.wait(timeout=30)
found = until(lambda: next((e for e in api("GET", "/server/mysql/slow-log")[1]["entries"] if "findme-slow" in e["sql"]), None))
check(found is not None, "a slow query is in the log", str(api("GET", "/server/mysql/slow-log")[1])[:300])
check(found and found["user"] == "dp1_app" and found["account"] == "dp1" and found["account_id"] == A1 and found["query_time"] >= 1.5 and found["at"] > 0 and found["db"] == "dp1_shop",
      "with its user, account, time and database", str(found))

# A long query is listed with its account.
long_q = start("SELECT SLEEP(120), 'findme-long'")
row = until(lambda: next(iter(mine(api("GET", "/server/mysql/processes")[1]["items"], command="Query")), None))
check(row is not None and "findme-long" in row["info"] and row["account"] == "dp1" and row["account_id"] == A1 and not row["protected"] and row["db"] == "dp1_shop",
      "a long query is listed with its account", str(row))
st, ps = api("GET", "/server/mysql/processes")
check(st == 200 and not any("PROCESSLIST" in x["info"].upper() for x in ps["items"]), "the panel's own query is not listed")

# End the query: the connection stays.
st, r = api("POST", f"/server/mysql/processes/{row['id']}/kill", {"query_only": True})
check(st == 204, "ending the query works", f"{st} {r}")
long_q.wait(timeout=20)
check(long_q.returncode != 0 or "1" in (long_q.stdout.read() or ""), "the client's query was interrupted", f"rc={long_q.returncode}")
st, ps = api("GET", "/server/mysql/processes")
check(not mine(ps["items"], command="Query"), "no query of the account runs any more")

# End a whole connection.
idle = start("SELECT SLEEP(120)")
row = until(lambda: next(iter(mine(api("GET", "/server/mysql/processes")[1]["items"], command="Query")), None))
st, r = api("POST", f"/server/mysql/processes/{row['id']}/kill", {"query_only": False})
check(st == 204, "ending the connection works", f"{st} {r}")
idle.wait(timeout=20)
check(not any(x["id"] == row["id"] for x in api("GET", "/server/mysql/processes")[1]["items"]), "and it is gone from the list")
st, r = api("POST", f"/server/mysql/processes/{row['id']}/kill", {"query_only": False})
check(st == 400, "ending it again is refused", f"{st}")

# The server's own connections.
st, ps = api("GET", "/server/mysql/processes")
own = [x for x in ps["items"] if x["protected"]]
if own:
    st, r = api("POST", f"/server/mysql/processes/{own[0]['id']}/kill", {"query_only": False})
    check(st == 400, "a connection of the server's own is refused", f"{st} {own[0]['user']}")
else:
    root_conn = subprocess.Popen(["mariadb", "-N", "-B", "-e", "SELECT SLEEP(30)"], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    row = until(lambda: next((x for x in api("GET", "/server/mysql/processes")[1]["items"] if x["user"] == "root"), None))
    st, r = api("POST", f"/server/mysql/processes/{row['id']}/kill", {"query_only": False}) if row else (0, "no root connection")
    check(st == 400, "a root connection is refused", f"{st} {r}")
    root_conn.kill()
st, r = api("POST", "/server/mysql/processes/0/kill", {"query_only": False})
check(st == 400, "a bad number is refused", f"{st}")

# Audit and access.
st, ev = api("GET", "/audit?action=database.kill&limit=10")
check(st == 200 and len(ev["items"]) >= 2 and all(i.get("account_id") == A1 for i in ev["items"][:2]), "the kills are audited with the account", f"{st} {str(ev)[:200]}")
for method, path, body in (("GET", "/server/mysql/processes", None), ("GET", "/server/mysql/slow-log", None), ("POST", "/server/mysql/processes/1/kill", {"query_only": True})):
    st, r = owner.call(method, path, body)
    check(st == 403, f"a customer cannot use {path}", f"{st}")

st, r = api("PUT", "/server/mysql/settings", {"preset": "", "custom": {}})
check(st == 200, "the settings are back to the defaults", f"{st}")
clean()
finish()
