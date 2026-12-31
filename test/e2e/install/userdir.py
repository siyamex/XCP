#!/usr/bin/env python3
"""End-to-end test of ~user URLs (ADM-WEB-10, ADR-0051), run as root on a
server where XCP is installed: off by default; on, an account's static files
are served at /~user/ on the server's own name (HTTP and HTTPS), never PHP
source, dot files or links to others' files, not on customer domains, not
for suspended accounts; off again, gone."""
import http.client, os, ssl, subprocess, time

from xcpe2e import admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "userdir test password 1234"
CONF = "/etc/apache2/xcp/userdir.conf"
insecure = ssl._create_unverified_context()


def get(path, host="panel.xcp.test", tls=True):
    c = http.client.HTTPSConnection("127.0.0.1", 2096, timeout=10, context=insecure) if tls else http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": host})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    c.close()
    return r.status, body


def terminate(names):
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in names:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


def wait_jobs():
    for _ in range(120):
        st, r = api("GET", "/server/jobs?status=queued")
        st2, r2 = api("GET", "/server/jobs?status=running")
        if not r.get("items") and not r2.get("items"):
            return
        time.sleep(0.5)


terminate(("udc1", "udc2"))
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids = {}
for n in ("udc1", "udc2"):
    st, a = api("POST", "/accounts", {"username": n, "domain": n + ".xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    ids[n] = a["id"]
as_user("udc1", "/home/udc1/public_html/hello.html", "STATIC PAGE")
as_user("udc1", "/home/udc1/public_html/secret.php", "<?php echo 'ran'; // DBPASS=hunter2")
as_user("udc1", "/home/udc1/public_html/OLD.PHP", "<?php // DBPASS=hunter2")
as_user("udc1", "/home/udc1/public_html/.env", "DBPASS=hunter2")
as_user("udc1", "/home/udc1/public_html/dump.sql", "DBPASS=hunter2")
subprocess.run(["runuser", "-u", "udc1", "--", "ln", "-sf", "/etc/passwd", "/home/udc1/public_html/passwd.txt"], check=True)
as_user("udc2", "/home/udc2/public_html/hello.html", "SECOND")

st, r = api("GET", "/server/settings")
was = next(i["value"] for i in r["items"] if i["key"] == "web.userdir")
check(was is False and not os.path.exists(CONF), "~user URLs are off by default", str(was))
st, body = get("/~udc1/hello.html")
check(st != 200, "so /~udc1/ is not served", f"{st}")

st, r = api("PUT", "/server/settings", {"values": {"web.userdir": True}})
check(st == 200, "the admin turns them on", f"{st} {str(r)[:200]}")
wait_jobs()
check(os.path.exists(CONF), "userdir.conf is written")
st, body = get("/~udc1/hello.html")
check(st == 200 and body == "STATIC PAGE", "a static file over HTTPS on the server's name", f"{st} {body[:80]}")
st, body = get("/~udc1/hello.html", tls=False, host="127.0.0.1")
check(st == 200 and body == "STATIC PAGE", "and over HTTP on its address", f"{st} {body[:80]}")
for p in ("/~udc1/secret.php", "/~udc1/OLD.PHP", "/~udc1/.env", "/~udc1/dump.sql", "/~udc1/secret.php/x", "/~udc1/%2eenv"):
    st, body = get(p)
    check(st in (403, 404) and "hunter2" not in body and "DBPASS" not in body, f"{p} is refused, no source", f"{st} {body[:80]}")
st, body = get("/~udc1/passwd.txt")
check(st == 403 and "root:" not in body, "a link to a file of another owner is refused", f"{st} {body[:80]}")
st, body = get("/~udc1/hello.html", host="udc2.xcp.test", tls=False)
check(st == 404 and "STATIC" not in body, "a customer domain does not answer /~udc1/", f"{st} {body[:80]}")
st, body = get("/~udc1/hello.html", host="udc1.xcp.test", tls=False)
check(st == 404, "not even its own", f"{st}")

st, body = get("/~udc2/hello.html")
check(st == 200 and body == "SECOND", "another account's too", f"{st} {body[:80]}")
st, a = api("POST", f"/accounts/{ids['udc2']}/suspend", {"reason": "userdir test"})
wait_job(a["job_id"])
st, body = get("/~udc2/hello.html")
check(st == 404 and "SECOND" not in body, "a suspended account's is gone", f"{st} {body[:80]}")

st, r = api("PUT", "/server/settings", {"values": {"web.userdir": False}})
check(st == 200, "the admin turns them off", f"{st}")
wait_jobs()
check(not os.path.exists(CONF), "userdir.conf is removed")
st, body = get("/~udc1/hello.html")
check(st != 200 and "STATIC" not in body, "/~udc1/ is gone", f"{st}")
st, body = get("/~udc1/hello.html", host="udc1.xcp.test", tls=False)
st2, body2 = get("/hello.html", host="udc1.xcp.test", tls=False)
check(st2 == 200 and body2 == "STATIC PAGE", "the account's own site still works", f"{st2} {body2[:80]}")
r = subprocess.run(["apachectl", "-t"], capture_output=True, text=True)
check(r.returncode == 0, "Apache's configuration is valid", r.stderr[-300:])

terminate(("udc1", "udc2"))
finish()
