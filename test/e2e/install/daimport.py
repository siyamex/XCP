#!/usr/bin/env python3
"""End-to-end test of importing a DirectAdmin backup (ADM-MIG-02, ADR-0062),
run as root on a server where XCP is installed: a backup laid out like
DirectAdmin's is read and imported; the main site keeps its folder
(domains/<domain>/public_html) and answers from its imported database with
the old password; the addon domain, the subdomain and the pointer work; the
mailbox keeps its password and mail; the rest of the home comes over."""
import gzip, hashlib, imaplib, io, os, shutil, ssl, subprocess, tarfile, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
USER, DOMAIN = "daold", "daold.xcp.test"
HOME = f"/home/{USER}"
MAILPW = "da mail password 123"
DBPW = "da db password 456"
insecure = ssl.create_default_context()
insecure.check_hostname = False
insecure.verify_mode = ssl.CERT_NONE


def add(tar, name, data):
    b = data.encode() if isinstance(data, str) else data
    ti = tarfile.TarInfo(name)
    ti.size, ti.mode, ti.mtime = len(b), 0o644, int(time.time())
    tar.addfile(ti, io.BytesIO(b))


def native(pw):
    return "*" + hashlib.sha1(hashlib.sha1(pw.encode()).digest()).hexdigest().upper()


def curl(host, path="/"):
    return subprocess.run(["curl", "-s", "-m", "20", "--resolve", f"{host}:80:127.0.0.1", f"http://{host}{path}"], capture_output=True, text=True).stdout


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == USER:
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
        wait_job(t["job_id"])

shadow = subprocess.run(["openssl", "passwd", "-6", "-salt", "dasaltxy", MAILPW], capture_output=True, text=True).stdout.strip()
rest = io.BytesIO()
with tarfile.open(fileobj=rest, mode="w:gz") as h:
    add(h, "notes/readme.txt", "home file")
    add(h, "imap/x/should-not-come", "no")
privs = "&".join(f"{p}_priv=Y" for p in ("select", "insert", "update", "delete", "create", "drop", "index", "alter", "create_tmp_table",
                                          "lock_tables", "execute", "create_view", "show_view", "create_routine", "alter_routine", "event", "trigger", "references"))
raw = io.BytesIO()
with tarfile.open(fileobj=raw, mode="w") as t:
    add(t, "backup/user.conf", f"username={USER}\ndomain={DOMAIN}\nemail=owner@example.com\npackage=gold\n")
    add(t, f"backup/{DOMAIN}/domain.conf", f"domain={DOMAIN}\n")
    add(t, f"backup/{DOMAIN}/subdomain.list", "blog\n")
    add(t, f"backup/{DOMAIN}/domain.pointers", "dapoint.xcp.test=type=alias\n")
    add(t, "backup/daaddon.xcp.test/domain.conf", "domain=daaddon.xcp.test\n")
    add(t, f"backup/{DOMAIN}/email/passwd", f"info:{shadow}:1000:1000::{HOME}/imap/{DOMAIN}/info:/bin/false\n")
    add(t, f"backup/{DOMAIN}/email/quota", "info:104857600\n")
    add(t, f"backup/{DOMAIN}/email/aliases", f"sales:info@{DOMAIN}\n")
    add(t, f"backup/{DOMAIN}/email/data/imap/info/Maildir/cur/1700000000.M1P1.old:2,S",
        f"From: a@example.com\r\nTo: info@{DOMAIN}\r\nSubject: da mail\r\n\r\nkept\r\n")
    add(t, "backup/crontab.conf", "MAILTO=owner@example.com\n1=*/15 * * * * /bin/true\n")
    add(t, f"backup/{USER}_shop.conf", f"{USER}_app=accesshosts=0=localhost&{privs}&passwd={native(DBPW)}\ndb_collation=utf8mb4_general_ci\n")
    add(t, f"backup/{USER}_shop.sql.gz", gzip.compress(f"CREATE DATABASE `{USER}_shop`;\nCREATE TABLE t (v varchar(20));\nINSERT INTO t VALUES ('da-dump');\n".encode()))
    add(t, "backup/home.tar.gz", rest.getvalue())
    add(t, f"domains/{DOMAIN}/public_html/index.php",
        f"<?php $d = new PDO('mysql:host=localhost;dbname={USER}_shop', '{USER}_app', '{DBPW}'); echo 'da ' . $d->query('SELECT v FROM t')->fetchColumn();")
    add(t, f"domains/{DOMAIN}/public_html/blog/index.html", "da blog")
    add(t, f"domains/{DOMAIN}/logs/access.log", "old log")
    add(t, "domains/daaddon.xcp.test/public_html/index.html", "da addon")
os.makedirs("/var/backups/xcp-import", exist_ok=True)
if shutil.which("zstd"):
    FILE = f"user.admin.{USER}.tar.zst"
    subprocess.run(["zstd", "-q", "-f", "-o", f"/var/backups/xcp-import/{FILE}"], input=raw.getvalue(), check=True)
else:
    FILE = f"user.admin.{USER}.tar.gz"
    with open(f"/var/backups/xcp-import/{FILE}", "wb") as f:
        f.write(gzip.compress(raw.getvalue()))

st, r = api("POST", "/imports/inspect", {"file": FILE})
job = wait_job(r["job_id"])
m = job.get("result") or {}
check(job["status"] == "succeeded" and m.get("source") == "directadmin" and m.get("user") == USER and len(m.get("domains", [])) == 3
      and m.get("databases") == [f"{USER}_shop"] and m.get("db_users") == [f"{USER}_app"], "a DirectAdmin backup is recognised and read", str(m)[:600])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, imp = api("POST", "/imports", {"file": FILE, "package_id": default, "password": "new account password 789"})
job = wait_job(imp["job_id"])
st, rec = api("GET", f"/imports/{imp['id']}")
check(job["status"] == "succeeded" and rec["status"] == "ok" and rec["source"] == "directadmin" and rec["username"] == USER,
      "the import succeeds", f"{job.get('error')} {rec.get('log', [])[-6:]}")
aid = rec["account_id"]
for _ in range(60):
    if curl(DOMAIN).startswith("da "):
        break
    time.sleep(1)
check(curl(DOMAIN) == "da da-dump", "the main site keeps its folder and reads its imported database with the old password", curl(DOMAIN))
check(curl("daaddon.xcp.test") == "da addon", "the addon domain", curl("daaddon.xcp.test"))
check(curl("blog." + DOMAIN) == "da blog", "the subdomain", curl("blog." + DOMAIN))
check(curl("dapoint.xcp.test") == "da da-dump", "the pointer shows the main site", curl("dapoint.xcp.test"))
check(open(f"{HOME}/notes/readme.txt").read() == "home file" and not os.path.exists(f"{HOME}/imap/x"), "the rest of the home comes over, DirectAdmin's mail folder does not")
check(not os.path.exists(f"{HOME}/domains/{DOMAIN}/logs/access.log"), "old logs stay out")
try:
    with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as im:
        im.login(f"info@{DOMAIN}", MAILPW)
        n = im.select("INBOX")[1][0].decode()
    check(n == "1", "the mailbox keeps its password and its mail", n)
except Exception as e:  # noqa: BLE001 - shown as the failure
    check(False, "the mailbox keeps its password and its mail", repr(e))
st, cron = api("GET", f"/accounts/{aid}/cron")
check("/bin/true" in str(cron) and "MAILTO" in "\n".join(rec["warnings"]), "the cron job came over, its setting is listed as not imported")

if not os.environ.get("KEEP"):
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": USER})
    wait_job(t["job_id"])
    os.remove(f"/var/backups/xcp-import/{FILE}")
finish()
