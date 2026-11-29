#!/usr/bin/env python3
"""End-to-end test of partial backups (USR-BAK-02) and restoring single
files and databases (USR-FILE-08), run as root on a server where XCP is
installed: a mail-only and a files-and-databases backup hold only those;
browsing shows a backup's folders; chosen files come back as the account's
own, without or with overwriting; a database comes back from its dump; and
nothing outside the home or another account's backup can be reached."""
import os, smtplib, subprocess, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "bkparts test password 1234"
HOME = "/home/bkp1"


def as_user(script):
    subprocess.run(["runuser", "-u", "bkp1", "--", "sh", "-c", script], check=True)


def sql(q):
    return subprocess.run(["mariadb", "-N", "-e", q], capture_output=True, text=True, check=True).stdout.strip()


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("bkp1", "bkp2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids = {}
for name in ("bkp1", "bkp2"):
    st, a = api("POST", "/accounts", {"username": name, "domain": name + ".xcp.test", "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    ids[name] = a["id"]
acct = ids["bkp1"]
user, other = Session(), Session()
user.login("bkp1", PW)
other.login("bkp2", PW)

as_user(f"echo original > {HOME}/public_html/a.txt; mkdir -p {HOME}/notes/deep; echo note > {HOME}/notes/b.txt; echo deeper > {HOME}/notes/deep/c.txt")
st, wz = user.call("POST", f"/accounts/{acct}/database-wizard", {"database": "shop", "user": "shopper", "password": PW})
wait_job(wz["job_id"])
sql("CREATE TABLE bkp1_shop.items (id INT PRIMARY KEY, name VARCHAR(40)); INSERT INTO bkp1_shop.items VALUES (1, 'from-the-backup')")
st, mb = user.call("GET", f"/accounts/{acct}/mail")
st, box = user.call("POST", f"/accounts/{acct}/mailboxes", {"domain_id": mb["domains"][0]["id"], "local": "info", "password": PW})
wait_job(box["job_id"])
msg = EmailMessage()
msg["From"], msg["To"], msg["Subject"] = "someone@example.org", "info@bkp1.xcp.test", "for the backup"
msg.set_content("mail marker")
with smtplib.SMTP("127.0.0.1", 25, timeout=30) as smtp:
    smtp.send_message(msg)
for _ in range(60):
    if subprocess.run(["sh", "-c", f"ls {HOME}/mail/bkp1.xcp.test/info/Maildir/new/* >/dev/null 2>&1"]).returncode == 0:
        break
    time.sleep(1)


def backup(parts):
    st, b = user.call("POST", f"/accounts/{acct}/backups", {"parts": parts})
    check(st == 202, f"a backup of {parts}", f"{st} {b}")
    wait_job(b["job_id"])
    st, o = user.call("GET", f"/accounts/{acct}/backups")
    return next(x for x in o["backups"] if x["id"] == b["id"])


def names(bid, path=""):
    st, l = user.call("GET", f"/backups/{bid}/browse?path={path}")
    return st, l


mail_only = backup(["mail"])
check(mail_only["status"] == "ok" and mail_only["parts"] == ["mail"], "a mail-only backup", str(mail_only))
st, l = names(mail_only["id"])
check(st == 200 and [e["name"] for e in l["entries"]] == ["mail"] and l["databases"] == [] and l["parts"] == ["mail"], "it holds the mail folder only", str(l)[:300])

fd = backup(["files", "databases"])
st, l = names(fd["id"])
got = [e["name"] for e in l["entries"]]
check(st == 200 and "mail" not in got and "public_html" in got and "notes" in got and l["databases"] == ["bkp1_shop"], "files and databases: no mail", str(l)[:300])
check(fd["size"] < 1 << 20 and mail_only["parts"] != fd["parts"], "both are recorded with their parts")

full = backup([])
check(full["parts"] == ["databases", "files", "mail"], "no parts: a full backup", str(full["parts"]))
st, l = names(full["id"], "notes")
check(st == 200 and [(e["name"], e["dir"]) for e in l["entries"]] == [("deep", True), ("b.txt", False)], "browse a folder, folders first", str(l)[:300])

# Change things, then bring some back.
as_user(f"echo changed > {HOME}/public_html/a.txt; rm -r {HOME}/notes")
sql("UPDATE bkp1_shop.items SET name = 'changed' WHERE id = 1")
st, r = user.call("POST", f"/backups/{full['id']}/restore-files", {"paths": ["public_html/a.txt", "notes"], "overwrite": False})
check(st == 202 and wait_job(r["job_id"])["status"] == "succeeded", "restore two paths without overwriting", f"{st} {r}")
check(open(f"{HOME}/public_html/a.txt").read() == "changed\n", "a file that exists stays as it is")
check(open(f"{HOME}/notes/deep/c.txt").read() == "deeper\n" and os.path.exists(f"{HOME}/notes/b.txt"), "a removed folder comes back with what was in it")
uid = os.stat(HOME).st_uid
check(os.stat(f"{HOME}/notes/deep/c.txt").st_uid == uid and os.stat(f"{HOME}/notes").st_uid == uid, "as the account's own files")
st, r = user.call("POST", f"/backups/{full['id']}/restore-files", {"paths": ["public_html/a.txt"], "overwrite": True})
wait_job(r["job_id"])
check(open(f"{HOME}/public_html/a.txt").read() == "original\n", "with overwrite it is replaced")
st, r = user.call("POST", f"/backups/{full['id']}/restore-files", {"databases": ["bkp1_shop"]})
check(st == 202 and wait_job(r["job_id"])["status"] == "succeeded", "restore the database", f"{st} {r}")
check(sql("SELECT name FROM bkp1_shop.items WHERE id = 1") == "from-the-backup", "its rows are the backup's", sql("SELECT name FROM bkp1_shop.items"))

for bad in (["../bkp2/public_html"], ["/etc/passwd/../../x"], ["notes/../../.."]):
    st, r = user.call("POST", f"/backups/{full['id']}/restore-files", {"paths": bad})
    check(st == 400, f"{bad} is refused", f"{st} {r}")
st, r = user.call("GET", f"/backups/{full['id']}/browse?path=../..")
check(st == 400, "so is browsing out of the home", f"{st}")
st, r = user.call("POST", f"/backups/{full['id']}/restore-files", {"databases": ["bkp2_x"]})
check(st == 400, "and another account's database", f"{st}")
st, _ = other.call("GET", f"/backups/{full['id']}/browse")
check(st == 404, "another account cannot browse it", f"{st}")
st, _ = other.call("POST", f"/backups/{full['id']}/restore-files", {"paths": ["notes"]})
check(st == 404, "nor restore from it", f"{st}")
st, r = user.call("POST", f"/accounts/{acct}/backups", {"parts": ["everything"]})
check(st == 400, "an unknown part is refused", f"{st}")

for n in ("bkp1", "bkp2"):
    st, t = api("POST", f"/accounts/{ids[n]}/terminate", {"confirm": n})
    wait_job(t["job_id"])
finish()
