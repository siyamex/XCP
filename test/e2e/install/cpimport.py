#!/usr/bin/env python3
"""End-to-end test of importing a cPanel backup (ADM-MIG-01, 05; ADR-0062),
run as root on a server where XCP is installed: a cpmove archive like
cPanel's is read, then imported: the site answers from its imported
database with the old database password, the addon, subdomain and parked
domain serve their folders, the mailbox keeps its password and its mail
(Sent folder too), the forwarder and cron job exist, cPanel's own folders
stay out, and the import record lists what did not come over."""
import hashlib, imaplib, io, os, pwd, ssl, subprocess, tarfile, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
USER, DOMAIN = "cpold", "cpold.xcp.test"
HOME = f"/home/{USER}"
MAILPW = "old mail password 123"
DBPW = "old db password 456"
FILE = "cpmove-cpold.tar.gz"
insecure = ssl.create_default_context()
insecure.check_hostname = False
insecure.verify_mode = ssl.CERT_NONE


def add(tar, name, data, mode=0o644):
    b = data.encode() if isinstance(data, str) else data
    ti = tarfile.TarInfo(name)
    ti.size, ti.mode, ti.mtime = len(b), mode, int(time.time())
    tar.addfile(ti, io.BytesIO(b))


def native(pw):
    return "*" + hashlib.sha1(hashlib.sha1(pw.encode()).digest()).hexdigest().upper()


def curl(host, path="/"):
    r = subprocess.run(["curl", "-s", "-m", "20", "--resolve", f"{host}:80:127.0.0.1", f"http://{host}{path}"], capture_output=True, text=True)
    return r.stdout


# Clean up an earlier run.
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == USER:
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
        wait_job(t["job_id"])

shadow = subprocess.run(["openssl", "passwd", "-6", "-salt", "e2esaltx", MAILPW], capture_output=True, text=True).stdout.strip()
home = io.BytesIO()
with tarfile.open(fileobj=home, mode="w") as h:
    add(h, "public_html/index.php", "<?php $d = new PDO('mysql:host=localhost;dbname=cpold_shop', 'cpold_app', '" + DBPW + "');"
        " echo 'imported ' . $d->query('SELECT v FROM t')->fetchColumn();")
    add(h, "public_html/blog/index.html", "the blog")
    add(h, "addon_site/index.html", "the addon site")
    add(h, f"mail/{DOMAIN}/info/cur/1700000000.M1P1.old:2,S", "From: a@example.com\r\nTo: info@cpold.xcp.test\r\nSubject: old mail\r\n\r\nkept\r\n")
    add(h, f"mail/{DOMAIN}/info/.Sent/cur/1700000001.M2P1.old:2,S", "From: info@cpold.xcp.test\r\nTo: b@example.com\r\nSubject: sent mail\r\n\r\nsent\r\n")
    add(h, f"mail/{DOMAIN}/info/dovecot.index.cache", "stale")
    add(h, f"etc/{DOMAIN}/shadow", f"info:{shadow}:19000::::::\n")
    add(h, f"etc/{DOMAIN}/passwd", f"info:x:1000:1000::{HOME}/mail/{DOMAIN}/info:{HOME}\n")
    add(h, f"etc/{DOMAIN}/quota", "info:104857600\n")
    add(h, ".cpanel/datastore/x", "cpanel's own")
    add(h, "tmp/session", "junk")
top = "cpmove-cpold/"
os.makedirs("/var/backups/xcp-import", exist_ok=True)
with tarfile.open(f"/var/backups/xcp-import/{FILE}", "w:gz") as t:
    add(t, top + "cp/cpold", f"DNS={DOMAIN}\nPLAN=gold\nCONTACTEMAIL=owner@example.com\n")
    add(t, top + "userdata/main", f"---\nmain_domain: {DOMAIN}\naddon_domains:\n  cpaddon.xcp.test: cpaddon.{DOMAIN}\nparked_domains:\n  - cppark.xcp.test\nsub_domains:\n  - cpaddon.{DOMAIN}\n  - blog.{DOMAIN}\n")
    add(t, top + f"userdata/cpaddon.{DOMAIN}", f"documentroot: {HOME}/addon_site\n")
    add(t, top + f"userdata/blog.{DOMAIN}", f"documentroot: {HOME}/public_html/blog\n")
    add(t, top + "mysql.sql", f"GRANT USAGE ON *.* TO 'cpold'@'localhost' IDENTIFIED BY PASSWORD '{native('x')}';\n"
        f"GRANT USAGE ON *.* TO 'cpold_app'@'localhost' IDENTIFIED BY PASSWORD '{native(DBPW)}';\n"
        "GRANT ALL PRIVILEGES ON `cpold\\_shop`.* TO 'cpold_app'@'localhost';\n")
    add(t, top + "mysql/cpold_shop.sql", "CREATE DATABASE `cpold_shop`;\nUSE `cpold_shop`;\nCREATE TABLE t (v varchar(20));\nINSERT INTO t VALUES ('from-dump');\n")
    add(t, top + f"va/{DOMAIN}", f"sales@{DOMAIN}: info@{DOMAIN}\n*: :fail: No such user\n")
    add(t, top + "cron/cpold", "MAILTO=owner@example.com\n*/10 * * * * /bin/true\n")
    add(t, top + f"dnszones/{DOMAIN}.db", "zone")
    add(t, top + "homedir.tar", home.getvalue())
os.chmod(f"/var/backups/xcp-import/{FILE}", 0o600)

st, files = api("GET", "/imports/files")
check(st == 200 and any(f["name"] == FILE for f in files["items"]), "the backup is in the import folder", str(files))
st, r = api("POST", "/imports/inspect", {"file": FILE})
job = wait_job(r["job_id"])
m = job.get("result") or {}
check(job["status"] == "succeeded" and m.get("user") == USER and len(m.get("domains", [])) == 3 and m.get("databases") == ["cpold_shop"]
      and m.get("mailboxes") == [f"info@{DOMAIN}"] and any("DNS zone" in w for w in m.get("warnings", [])), "reading it lists what it holds", str(m)[:600])

st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, imp = api("POST", "/imports", {"file": FILE, "package_id": default, "password": "new account password 789"})
check(st == 202, "the import starts", f"{st} {imp}")
job = wait_job(imp["job_id"])
st, rec = api("GET", f"/imports/{imp['id']}")
check(job["status"] == "succeeded" and rec["status"] == "ok", "the import succeeds", f"{job.get('error')} {rec.get('log', [])[-5:]}")
ws = "\n".join(rec["warnings"])
check("catch-all" in ws and "MAILTO" in ws and "DNS zone" in ws, "the record lists what did not come over", ws)
aid = rec["account_id"]
for _ in range(60):  # the site jobs of the domains
    if "imported" in curl(DOMAIN):
        break
    time.sleep(1)

check(curl(DOMAIN) == "imported from-dump", "the site answers from its imported database with the old password", curl(DOMAIN))
check(curl("cpaddon.xcp.test") == "the addon site", "the addon domain serves its folder", curl("cpaddon.xcp.test"))
check(curl("blog." + DOMAIN) == "the blog", "the subdomain serves its folder", curl("blog." + DOMAIN))
check(curl("cppark.xcp.test") == "imported from-dump", "the parked domain shows the main site", curl("cppark.xcp.test"))
uid = pwd.getpwnam(USER).pw_uid
check(os.stat(f"{HOME}/public_html/index.php").st_uid == uid, "the files belong to the account")
check(not os.path.exists(f"{HOME}/.cpanel") and not os.path.exists(f"{HOME}/tmp/session") and not os.path.exists(f"{HOME}/etc/{DOMAIN}/shadow"),
      "cPanel's own folders stay out")
check(not os.path.exists(f"{HOME}/mail/{DOMAIN}/info/Maildir/dovecot.index.cache"), "Dovecot's old caches are dropped")

try:
    with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as im:
        im.login(f"info@{DOMAIN}", MAILPW)
        n = im.select("INBOX")[1][0].decode()
        typ, data = im.fetch("1", "(BODY.PEEK[HEADER.FIELDS (SUBJECT)])")
        subject = data[0][1].decode().strip()
        boxes = " ".join(b.decode() for b in im.list()[1])
        sent = im.select("Sent")[1][0].decode() if "Sent" in boxes else "0"
    check(n == "1" and "old mail" in subject and sent == "1", "the mailbox keeps its password, its mail and its Sent folder", f"{n} {subject} {boxes} {sent}")
except Exception as e:  # noqa: BLE001 - shown as the failure
    check(False, "the mailbox keeps its password, its mail and its Sent folder", repr(e))

st, fw = api("GET", f"/accounts/{aid}/mail")
check(st == 200 and f"sales@{DOMAIN}" in str(fw), "the forwarder came over", str(fw)[:300])
st, cron = api("GET", f"/accounts/{aid}/cron")
check(st == 200 and "/bin/true" in str(cron), "the cron job came over", str(cron)[:300])
st, dbs = api("GET", f"/accounts/{aid}/databases")
check(any(u["name"] == "cpold_app" for u in dbs["users"]), "the database user came over", str(dbs)[:300])

st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": USER})
wait_job(t["job_id"])
os.remove(f"/var/backups/xcp-import/{FILE}")
finish()
