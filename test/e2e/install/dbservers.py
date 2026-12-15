#!/usr/bin/env python3
"""End-to-end test of external MariaDB servers (ADM-DB-06, ADR-0118), run as root on a server where XCP is installed. A second MariaDB,
started on this machine on port 3307 with a certificate of its own and TLS required, plays the external server: the panel signs in to
it over the network with the certificate checked, an account made while it is the default has its databases and users there (not on this
server's MariaDB), applications are told its host and port, a backup and a restore go through the network, a local account is untouched, a
dead external server stalls nothing local, and terminating the account clears the server. It was not tried against a managed service."""
import os, shutil, sqlite3, subprocess, time

from xcpe2e import Session, admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
PW = "ext db e2e password 1234"
ADMIN_PW = "the external admin password 42"
DIR2, RUN2, TLS = "/var/lib/xcp-db2", "/run/xcp-db2", "/var/lib/xcp-db2-tls"
SOCK2, PORT = RUN2 + "/db2.sock", 3307
CA = TLS + "/ca.pem"
proc = None


def sh(*cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def sql2(q):
    return sh("mariadb", f"--socket={SOCK2}", "-N", "-B", "-e", q).stdout.strip()


def sql1(q):
    return sh("mariadb", "-N", "-B", "-e", q).stdout.strip()


def start2():
    global proc
    proc = subprocess.Popen(
        ["mariadbd", "--no-defaults", "--user=mysql", f"--datadir={DIR2}", f"--port={PORT}", "--bind-address=127.0.0.1", f"--socket={SOCK2}",
         f"--pid-file={RUN2}/db2.pid", "--skip-name-resolve", f"--ssl-ca={CA}", f"--ssl-cert={TLS}/server.pem", f"--ssl-key={TLS}/server.key",
         "--require-secure-transport=ON"],
        stdout=subprocess.DEVNULL, stderr=open("/tmp/xcp-db2.log", "w"))
    for _ in range(120):
        if sh("mariadb", f"--socket={SOCK2}", "-e", "SELECT 1").returncode == 0:
            return True
        time.sleep(0.5)
    return False


def stop2():
    global proc
    if proc and proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(30)
        except subprocess.TimeoutExpired:
            proc.kill()
    proc = None


def setup2():
    for d in (DIR2, RUN2, TLS):
        shutil.rmtree(d, ignore_errors=True)
        os.makedirs(d)
    sh("chown", "mysql:mysql", DIR2, RUN2)
    os.chmod(TLS, 0o755)
    ext = TLS + "/ext.cnf"
    open(ext, "w").write("subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth\n")
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", TLS + "/ca.key", "-out", CA, "-days", "2", "-subj", "/CN=xcp e2e db ca")
    sh("openssl", "req", "-newkey", "rsa:2048", "-nodes", "-keyout", TLS + "/server.key", "-out", TLS + "/server.csr", "-subj", "/CN=127.0.0.1")
    sh("openssl", "x509", "-req", "-in", TLS + "/server.csr", "-CA", CA, "-CAkey", TLS + "/ca.key", "-CAcreateserial", "-out", TLS + "/server.pem", "-days", "2", "-extfile", ext)
    sh("chown", "mysql:mysql", TLS + "/server.key", TLS + "/server.pem")
    r = sh("mariadb-install-db", "--no-defaults", "--user=mysql", f"--datadir={DIR2}", "--skip-test-db", "--auth-root-authentication-method=socket")
    if r.returncode != 0:
        print(r.stdout[-400:], r.stderr[-400:])
        return False
    if not start2():
        print(open("/tmp/xcp-db2.log").read()[-800:])
        return False
    sql2(f"CREATE USER 'xcp_admin'@'127.0.0.1' IDENTIFIED BY '{ADMIN_PW}'; GRANT ALL PRIVILEGES ON *.* TO 'xcp_admin'@'127.0.0.1' WITH GRANT OPTION")
    return True


def clean():
    st, ex = api("GET", "/accounts?limit=500")
    for a in ex["items"]:
        if a["username"] in ("ext1", "loc1"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    api("PUT", "/server/db-default", {"id": ""})
    st, l = api("GET", "/server/db-servers")
    for x in (l or {}).get("items", []):
        if x["name"] == "Ext E2E":
            api("DELETE", f"/server/db-servers/{x['id']}")


def profile(**kw):
    p = {"name": "Ext E2E", "host": "127.0.0.1", "port": PORT, "admin_user": "xcp_admin", "password": ADMIN_PW, "ca": open(CA).read(), "client_host": "127.0.0.1"}
    p.update(kw)
    return p


clean()
try:
    if not check(setup2(), "a second MariaDB runs on port 3307 with TLS required", ""):
        pass
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]

    def make_account(name):
        st, a = api("POST", "/accounts", {"username": name, "domain": name + ".xcp.test", "package_id": pkg, "password": PW})
        wait_job(a["job_id"])
        u = Session()
        u.login(name, PW)
        return a["id"], u

    loc_id, loc = make_account("loc1")  # before there is an external server: on this one

    st, t = api("POST", "/server/db-servers/test", profile(ca=""))
    check(st == 200 and not t["ok"] and ("certificate" in t["detail"] or "x509" in t["detail"]), "without the CA the server's certificate is not trusted, so it is refused", f"{st} {t}")
    st, t = api("POST", "/server/db-servers/test", profile(password="not the password"))
    check(st == 200 and not t["ok"], "a wrong password is refused", f"{st} {t}")
    st, t = api("POST", "/server/db-servers/test", profile(port=3399))
    check(st == 200 and not t["ok"], "a port nothing listens on is refused", f"{st} {t}")
    st, t = api("POST", "/server/db-servers/test", profile())
    check(st == 200 and t["ok"] and t["version"], "with the CA and the password it connects", f"{st} {t}")
    sql2("CREATE USER 'weak'@'127.0.0.1' IDENTIFIED BY 'weak password 1'; GRANT SELECT ON *.* TO 'weak'@'127.0.0.1'")
    st, t = api("POST", "/server/db-servers/test", profile(admin_user="weak", password="weak password 1"))
    check(st == 200 and not t["ok"] and "ALL PRIVILEGES" in t["detail"], "an account that cannot make users is refused", f"{st} {t}")
    st, bad = api("POST", "/server/db-servers", profile(client_host="%"))
    check(st == 400, "a client host of % is refused", f"{st}")

    st, srv = api("POST", "/server/db-servers", profile())
    check(st == 201 and srv["host"] == "127.0.0.1" and "password" not in srv, "the server is added", f"{st} {srv}")
    path = "/etc/xcp/secrets/db-servers.json"
    check(os.path.isfile(path) and oct(os.stat(path).st_mode & 0o777) == "0o600" and os.stat(path).st_uid == 0, "the agent keeps it root-only", "")
    db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
    leaked = db.execute("SELECT COUNT(*) FROM audit_events WHERE details LIKE ?", (f"%{ADMIN_PW}%",)).fetchone()[0]
    sealed = db.execute("SELECT password FROM db_servers WHERE id = ?", (srv["id"],)).fetchone()[0]
    db.close()
    check(leaked == 0 and ADMIN_PW not in sealed, "the password is sealed and not in the audit log", f"{leaked}")
    st, r = api("PUT", "/server/db-default", {"id": srv["id"]})
    check(st == 204, "it becomes the default for new accounts", f"{st}")

    ext_id, ext = make_account("ext1")
    st, w = ext.call("POST", f"/accounts/{ext_id}/database-wizard", {"database": "shop", "user": "app", "password": PW})
    check(st in (200, 201, 202), "the account makes a database and a user", f"{st} {w}")
    wait_job(w.get("job_id", ""))
    check(sql2("SHOW DATABASES LIKE 'ext1_shop'") == "ext1_shop", "the database is on the external server", sql2("SHOW DATABASES"))
    check(sql1("SHOW DATABASES LIKE 'ext1_shop'") == "", "and not on this server's MariaDB", "")
    check(sql2("SELECT host FROM mysql.user WHERE user = 'ext1_app'") == "127.0.0.1" and sql1("SELECT COUNT(*) FROM mysql.user WHERE user = 'ext1_app'") == "0",
          "its user is made for the client host there only", sql2("SELECT user, host FROM mysql.user WHERE user LIKE 'ext1_%'"))
    st, o = ext.call("GET", f"/accounts/{ext_id}/databases")
    check(st == 200 and o["host"] == "127.0.0.1" and o["port"] == PORT and o["external_server"] == "Ext E2E" and o["phpmyadmin"] is False and o["server"] == "ok",
          "applications are told the external host and port, and phpMyAdmin is off", f"{st} {o}")
    st, w2 = loc.call("POST", f"/accounts/{loc_id}/database-wizard", {"database": "shop", "user": "app", "password": PW})
    wait_job(w2.get("job_id", ""))
    check(sql1("SHOW DATABASES LIKE 'loc1_shop'") == "loc1_shop" and sql2("SHOW DATABASES LIKE 'loc1_shop'") == "", "an account made before stays on this server", "")
    st, o2 = loc.call("GET", f"/accounts/{loc_id}/databases")
    check(o2["host"] == "localhost" and not o2.get("external_server"), "and is told localhost", f"{o2.get('host')}")

    # The user works over the network with TLS, and not without it.
    cl = ["mariadb", "--host=127.0.0.1", f"--port={PORT}", "--user=ext1_app", f"--password={PW}", "ext1_shop", "-N", "-B"]
    r = sh(*cl, "--ssl", "--ssl-verify-server-cert", f"--ssl-ca={CA}", "-e", "CREATE TABLE t (a INT); INSERT INTO t VALUES (1), (2); SELECT COUNT(*) FROM t")
    check(r.returncode == 0 and r.stdout.strip() == "2", "the account's user works on the external server over TLS", r.stderr[:200])
    r = sh(*cl, "--skip-ssl", "-e", "SELECT 1")
    check(r.returncode != 0, "and is refused without it", r.stdout[:100])

    # Backup and restore go through the network.
    st, b = ext.call("POST", f"/accounts/{ext_id}/backups")
    j = wait_job(b["job_id"])
    check(st == 202 and j["status"] == "succeeded", "a backup of the account runs", f"{st} {j}")
    st, lst = ext.call("GET", f"/accounts/{ext_id}/backups")
    bk = lst["backups"][0]
    tar = sh("sh", "-c", f"tar -tzf /var/backups/xcp/ext1/{bk['file']} 2>/dev/null || zstd -dc /var/backups/xcp/ext1/{bk['file']} | tar -t")
    check("ext1_shop" in tar.stdout, "its archive holds the database dump", tar.stdout[:300] + tar.stderr[:200])
    sql2("DROP TABLE ext1_shop.t")
    st, r = ext.call("POST", f"/backups/{bk['id']}/restore-files", {"databases": ["ext1_shop"]})
    j = wait_job(r.get("job_id", ""))
    check(st == 202 and j["status"] == "succeeded", "the database is restored from it", f"{st} {j}")
    check(sql2("SELECT COUNT(*) FROM ext1_shop.t") == "2", "the rows are back on the external server", sql2("SHOW TABLES FROM ext1_shop"))

    # Export and maintain use the same server.
    st, r = ext.call("POST", f"/databases/{w['database']['id']}/maintain", {"action": "check"})
    check(st in (200, 202), "a table check runs there", f"{st} {r}")

    # A dead external server stalls nothing local.
    stop2()
    t0 = time.time()
    st, w3 = loc.call("POST", f"/accounts/{loc_id}/database-wizard", {"database": "two", "user": "app2", "password": PW})
    j = wait_job(w3.get("job_id", ""))
    check(j["status"] == "succeeded" and sql1("SHOW DATABASES LIKE 'loc1_two'") == "loc1_two" and time.time() - t0 < 30, "with the external server down, a local account still makes databases", f"{j} {time.time() - t0:.0f}s")
    st, o = ext.call("GET", f"/accounts/{ext_id}/databases")
    check(st == 200 and o["server"] != "ok", "the external account's page says the server did not answer", f"{st} {o.get('server')}")
    check(start2(), "the external server comes back", "")
    time.sleep(1)

    # The server cannot be removed while an account is on it; terminating the account clears it.
    st, r = api("DELETE", f"/server/db-servers/{srv['id']}")
    check(st == 409 and r.get("code") == "in_use", "a server with an account is not removed", f"{st} {r}")
    st, t = api("POST", f"/accounts/{ext_id}/terminate", {"confirm": "ext1"})
    j = wait_job(t["job_id"])
    check(j["status"] == "succeeded" and sql2("SHOW DATABASES LIKE 'ext1_%'") == "" and sql2("SELECT COUNT(*) FROM mysql.user WHERE user LIKE 'ext1_%'") == "0",
          "terminating the account removes its databases and users from the external server", f"{j} {sql2('SHOW DATABASES')}")
    api("PUT", "/server/db-default", {"id": ""})
    st, r = api("DELETE", f"/server/db-servers/{srv['id']}")
    check(st == 204, "then the server is removed", f"{st} {r}")
    st, lst = api("GET", "/server/db-servers")
    check(not [x for x in lst["items"] if x["name"] == "Ext E2E"], "and gone from the list", "")
finally:
    clean()
    stop2()
    for d in (DIR2, RUN2, TLS):
        shutil.rmtree(d, ignore_errors=True)
finish()
