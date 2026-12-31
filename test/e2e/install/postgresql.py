#!/usr/bin/env python3
"""End-to-end test of PostgreSQL (ADM-DB-07, USR-DB-08, ADR-0058), run as
root on a server where XCP is installed: it is installed off; customers
cannot make PostgreSQL databases until the admin turns it on; a customer's
database and users then work with passwords from this server, users with
everything share the tables, a read-only user only reads, another account
cannot get in, suspension locks the users, and deleting and terminating
remove everything."""
import os, re, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "postgresql test password 1234"
UPW = "pg user password 5678"


def psql(user, db, sql, password=UPW):
    env = dict(os.environ, PGPASSWORD=password, PGCONNECT_TIMEOUT="5")
    r = subprocess.run(["psql", "-X", "-q", "-A", "-t", "-h", "127.0.0.1", "-U", user, "-d", db, "-v", "ON_ERROR_STOP=1", "-c", sql],
                       capture_output=True, text=True, env=env, timeout=30)
    return r.returncode, (r.stdout + r.stderr).strip()


def su(sql, db="postgres"):
    return subprocess.run(["runuser", "-u", "postgres", "--", "psql", "-X", "-A", "-t", "-d", db, "-c", sql],
                          capture_output=True, text=True, cwd="/", timeout=30).stdout.strip()


st, existing = api("GET", "/accounts")
for a in existing["items"]:  # an earlier run's, removed while PostgreSQL is on if it was left on
    if a["username"] in ("pg1", "pg2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pg = api("GET", "/server/postgresql")
check(st == 200 and pg["installed"], "PostgreSQL is installed", str(pg))
if pg["enabled"]:
    api("PUT", "/server/postgresql", {"enabled": False})
st, pg = api("GET", "/server/postgresql")
check(not pg["enabled"] and not pg["running"], "it is off", str(pg))
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("pg1", "pg2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login("pg1", PW)
u2.login("pg2", PW)
A1 = accts["pg1"]

st, r = u1.call("POST", f"/accounts/{A1}/databases", {"name": "shop", "engine": "pgsql"})
check(st == 409 and r.get("code") == "pg_off", "off: a customer cannot make a PostgreSQL database", f"{st} {r}")
st, o = u1.call("GET", f"/accounts/{A1}/databases")
check(o["postgresql"] is False, "and the page does not offer it")
st, r = u1.call("PUT", "/server/postgresql", {"enabled": True})
check(st == 403, "a customer cannot turn it on", str(st))

st, pg = api("PUT", "/server/postgresql", {"enabled": True})
check(st == 200 and pg["enabled"] and pg["running"], "the admin turns it on", f"{st} {pg}")
hba = su("SHOW hba_file")
check("Managed by XCP" in open(hba).read(), "XCP's pg_hba.conf is in use", hba)
check(su("SHOW listen_addresses") == "localhost", "it listens on this server only")

st, w = u1.call("POST", f"/accounts/{A1}/database-wizard", {"engine": "pgsql", "database": "shop", "user": "app", "password": UPW})
check(st == 202 and w["host"] == "127.0.0.1" and w["database"]["engine"] == "pgsql", "the wizard makes a PostgreSQL database", f"{st} {w}")
u1.wait_job(w["job_id"])
rc, out = psql("pg1_app", "pg1_shop", "CREATE TABLE items (id serial PRIMARY KEY, name text); INSERT INTO items (name) VALUES ('one'); SELECT count(*) FROM items;")
check(rc == 0 and out.endswith("1"), "the user logs in with its password and makes a table", out)
check(su("SELECT tableowner FROM pg_tables WHERE tablename = 'items'", "pg1_shop") == "xcp:pg1_shop", "the table belongs to the database, not the user")
rc, out = psql("pg1_app", "pg1_shop", "SELECT 1", password="wrong password")
check(rc != 0 and "password authentication failed" in out, "a wrong password is refused", out)

# A second user with everything shares the table; a read-only one only reads.
st, app2 = u1.call("POST", f"/accounts/{A1}/database-users", {"engine": "pgsql", "name": "app2", "password": UPW})
st, ro = u1.call("POST", f"/accounts/{A1}/database-users", {"engine": "pgsql", "name": "reader", "password": UPW})
st, r = u1.call("PUT", f"/database-users/{app2['id']}/grants/{w['database']['id']}", {"privileges": ["ALL"]})
u1.wait_job(r["job_id"])
st, r = u1.call("PUT", f"/database-users/{ro['id']}/grants/{w['database']['id']}", {"privileges": ["SELECT"]})
check(st == 202, "a read-only grant", f"{st} {r}")
u1.wait_job(r["job_id"])
rc, out = psql("pg1_app2", "pg1_shop", "INSERT INTO items (name) VALUES ('two'); SELECT count(*) FROM items;")
check(rc == 0 and out.endswith("2"), "another user with everything uses the same table", out)
rc, out = psql("pg1_reader", "pg1_shop", "SELECT count(*) FROM items;")
check(rc == 0 and out == "2", "the read-only user reads", out)
rc, out = psql("pg1_reader", "pg1_shop", "INSERT INTO items (name) VALUES ('x');")
check(rc != 0 and "permission denied" in out, "but cannot write", out)
psql("pg1_app", "pg1_shop", "CREATE TABLE later (id int); INSERT INTO later VALUES (7);")
rc, out = psql("pg1_reader", "pg1_shop", "SELECT id FROM later;")
check(rc == 0 and out == "7", "and reads tables made after the grant", out)

# Another account cannot get in; a user with no grant cannot either.
st, w2 = u2.call("POST", f"/accounts/{accts['pg2']}/database-wizard", {"engine": "pgsql", "database": "db", "user": "x", "password": UPW})
u2.wait_job(w2["job_id"])
rc, out = psql("pg2_x", "pg1_shop", "SELECT 1")
check(rc != 0 and "permission denied" in out, "another account's user cannot connect", out)
st, lone = u1.call("POST", f"/accounts/{A1}/database-users", {"engine": "pgsql", "name": "lone", "password": UPW})
u1.wait_job(lone["job_id"])
rc, out = psql("pg1_lone", "pg1_shop", "SELECT 1")
check(rc != 0 and "permission denied" in out, "a user without a grant cannot connect", out)
st, r = u2.call("PUT", f"/database-users/{lone['id']}/grants/{w['database']['id']}", {"privileges": ["ALL"]})
check(st in (403, 404), "another customer cannot grant on it", str(st))

st, o = u1.call("GET", f"/accounts/{A1}/databases")
db = next(d for d in o["databases"] if d["name"] == "pg1_shop")
check(o["postgresql"] and db["engine"] == "pgsql" and (db["size_bytes"] or 0) > 0, "the page shows the database with its size", str(db))

# Rename: the users keep working on the new name.
st, r = u1.call("PUT", f"/databases/{db['id']}", {"name": "store"})
check(st == 202, "rename", f"{st} {r}")
u1.wait_job(r["job_id"])
rc, out = psql("pg1_app", "pg1_store", "INSERT INTO items (name) VALUES ('three'); SELECT count(*) FROM items;")
check(rc == 0 and out.endswith("3"), "after a rename the user works on the new name", out)
check(su("SELECT tableowner FROM pg_tables WHERE tablename = 'items'", "pg1_store") == "xcp:pg1_store", "and objects still belong to the database")

# Suspension locks the users.
st, r = api("POST", f"/accounts/{A1}/suspend", {"reason": "e2e"})
wait_job(r["job_id"])
rc, out = psql("pg1_app", "pg1_store", "SELECT 1")
check(rc != 0 and "not permitted to log in" in out, "a suspended account's users cannot log in", out)
st, r = api("POST", f"/accounts/{A1}/unsuspend")
wait_job(r["job_id"])
rc, out = psql("pg1_app", "pg1_store", "SELECT 1")
check(rc == 0, "unsuspended, they can again", out)
u1 = Session()  # suspension ended the customer's panel session
u1.login("pg1", PW)

# Backups hold the PostgreSQL database; restoring it puts the rows back as
# the database's own, and a backup only restores into its own account.
st, b = u1.call("POST", f"/accounts/{A1}/backups", {"parts": ["databases"]})
check(st == 202, "a backup of the databases", f"{st} {b}")
u1.wait_job(b["job_id"])
st, l = u1.call("GET", f"/backups/{b['id']}/browse")
check(st == 200 and "pgsql:pg1_store" in l["databases"], "the backup lists the PostgreSQL database", str(l.get("databases")))
psql("pg1_app", "pg1_store", "DELETE FROM items; DROP TABLE later;")
st, r = u1.call("POST", f"/backups/{b['id']}/restore-files", {"databases": ["pgsql:pg1_store"]})
job = u1.wait_job(r["job_id"]) if st == 202 else {"status": st, "r": r}
check(job["status"] == "succeeded", "restore the PostgreSQL database", str(job))
rc, out = psql("pg1_app", "pg1_store", "SELECT count(*) FROM items; SELECT id FROM later;")
check(rc == 0 and out.split() == ["3", "7"], "the rows and the dropped table are back", out)
check(su("SELECT tableowner FROM pg_tables WHERE tablename = 'later'", "pg1_store") == "xcp:pg1_store", "and belong to the database")
rc, out = psql("pg1_reader", "pg1_store", "SELECT id FROM later;")
check(rc == 0 and out == "7", "the read-only user reads the restored table", out)
check(su("SELECT count(*) FROM pg_roles WHERE rolname LIKE 'xcp:restore:%'") == "0", "the restore's temporary role is gone")
st, r = u1.call("POST", f"/backups/{b['id']}/restore-files", {"databases": ["pgsql:pg1_nothere"]})
check(st == 400, "a database the account does not have is refused", str(st))

# Adminer (ADR-0257): one click signs in once, only to this account's databases; what is made there belongs to the customer's database.
def web(url, *args):
    out = subprocess.run(["curl", "-sk", "-m", "20", "-b", "/tmp/adm.jar", "-c", "/tmp/adm.jar", "-w", "\n%{http_code} %{redirect_url}", *args, url], capture_output=True, text=True).stdout
    body, _, tail = out.rpartition("\n")
    return body, *tail.split(" ", 1)


if os.path.exists("/tmp/adm.jar"):
    os.remove("/tmp/adm.jar")
base = "https://127.0.0.1:2096/adminer/"
body, code, _ = web(base + "?pgsql=&username=postgres")
check(code == "200" and "control panel" in body and "<form" not in body, "without a ticket Adminer shows no sign-in form", f"{code} {body[:200]}")
st, r = u1.call("POST", f"/accounts/{accts['pg1']}/adminer")
check(st == 200 and "/adminer/?ticket=" in r.get("url", ""), "the customer opens Adminer", f"{st} {r}")
ticket = base + "?" + r["url"].split("?", 1)[1]
_, code, home = web(ticket)
page, code2, _ = web(home, "-L")  # to the schema
check(code == "302" and code2 == "200" and "items" in page and "pg2" not in page, "it lists the account's tables and no other account", f"{code} {home} {code2} {page[:600]}")
check(web(ticket)[1] == "403", "the link works once")
sql = home + "&ns=public&sql="
token = re.search(r"name=['\"]?token['\"]? value=['\"]([^'\"]+)", web(sql)[0])
out, code, _ = web(sql, "--form-string", "query=CREATE TABLE from_adminer (id int); INSERT INTO from_adminer VALUES (42);", "--form-string", f"token={token and token.group(1)}")
check(psql("pg1_app", "pg1_store", "INSERT INTO from_adminer VALUES (43) RETURNING id;") == (0, "43"), "a table made in Adminer is the customer's own", out[-600:])
codes = [web(base + q)[1] for q in ("?server=127.0.0.1&username=root", "?sqlite=&username=x&db=/etc/passwd", "adminer.php")]
_, code, to = web(base + "?pgsql=evil.example&username=postgres")
check(codes == ["400", "400", "404"] and code == "302" and "evil" not in to, "no other server or role can be reached", f"{codes} {code} {to}")
role = su("SELECT rolname FROM pg_roles WHERE rolname LIKE 'xcp\\_sso\\_pg1\\_%' AND rolvaliduntil < now() + interval '5 hours'")
check(role.count("xcp_sso_pg1_") == 1, "the role is temporary", role)

# Export into the home and import again: what came after the export and is in the dump is replaced; a dump cannot leave its database.
st, r = u1.call("POST", f"/databases/{db['id']}/export")
job = u1.wait_job(r["job_id"]) if st == 202 else {"status": st, "r": r}
check(job["status"] == "succeeded" and job["result"]["path"].startswith("db-dumps/pg1_store-"), "export the PostgreSQL database", str(job))
psql("pg1_app", "pg1_store", "DELETE FROM items;")
st, r = u1.call("POST", f"/databases/{db['id']}/import", {"path": job["result"]["path"]})
job = u1.wait_job(r["job_id"]) if st == 202 else {"status": st, "r": r}
rc, out = psql("pg1_app", "pg1_store", "SELECT count(*) FROM items;")
check(job["status"] == "succeeded" and out == "3", "the import puts the rows back", f"{job} {out}")
subprocess.run(["runuser", "-u", "pg1", "--", "tee", "/home/pg1/evil.sql"], input=b"CREATE ROLE pg1_evil SUPERUSER;\n", stdout=subprocess.DEVNULL, check=True)
st, r = u1.call("POST", f"/databases/{db['id']}/import", {"path": "evil.sql"})
check(u1.wait_job(r["job_id"])["status"] == "failed" and su("SELECT count(*) FROM pg_roles WHERE rolname = 'pg1_evil'") == "0", "a dump cannot make roles")

# Deleting a user and a database removes them from PostgreSQL.
st, r = u1.call("DELETE", f"/database-users/{ro['id']}")
u1.wait_job(r["job_id"])
check(su("SELECT count(*) FROM pg_roles WHERE rolname = 'pg1_reader'") == "0", "a deleted user is gone")
st, r = u1.call("DELETE", f"/databases/{db['id']}")
u1.wait_job(r["job_id"])
for _ in range(20):
    if su("SELECT count(*) FROM pg_database WHERE datname = 'pg1_store'") == "0":
        break
    time.sleep(0.5)
check(su("SELECT count(*) FROM pg_database WHERE datname = 'pg1_store'") == "0" and su("SELECT count(*) FROM pg_roles WHERE rolname = 'xcp:pg1_store'") == "0",
      "a deleted database is dropped with its owner role")

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
left = su("SELECT count(*) FROM pg_roles WHERE rolname LIKE 'pg1\\_%' OR rolname LIKE 'pg2\\_%' OR rolname LIKE 'xcp:pg_\\_%' OR rolname LIKE 'xcp\\_sso\\_pg1\\_%'") + "/" + \
    su("SELECT count(*) FROM pg_database WHERE datname LIKE 'pg2\\_%'")
check(left == "0/0", "terminating removes the accounts' databases and roles", left)
st, r = api("GET", "/audit?action=postgresql.set&limit=5")
check(len(r["items"]) >= 1, "turning it on is audited")

st, pg = api("PUT", "/server/postgresql", {"enabled": False})
check(st == 200 and not pg["enabled"] and not pg["running"], "the admin turns it off again", str(pg))
finish()
