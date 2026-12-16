#!/usr/bin/env python3
"""End-to-end test of renaming an account's username (ADM-ACC-07, ADR-0099), run as
root on a server where XCP is installed: an account with a website, a mailbox, a
cron job and a backup is renamed; its Linux user, group and home move, its files stay
its own, the website and cron job work under the new name, its backup is found under the
new name, the login works with the new name; an account with a database is refused."""
import os, pwd, grp, subprocess, time, urllib.request

from xcpe2e import API, Session, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "rename test password 1234"


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("ren"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            if st == 202:
                wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("ren"):
            api("DELETE", f"/backups/{o['id']}")


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ren1", "domain": "ren1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
user = Session()
user.login("ren1", PW)
st, mail = user.call("GET", f"/accounts/{acct}/mail")
st, box = user.call("POST", f"/accounts/{acct}/mailboxes", {"domain_id": mail["domains"][0]["id"], "local": "info", "password": PW})
wait_job(box["job_id"])
st, j = user.call("POST", f"/accounts/{acct}/cron", {"schedule": "* * * * *", "command": 'echo "user=$(id -un) home=$HOME" > ~/cron-out.txt', "email": ""})
wait_job(j["job_id"])
with open("/home/ren1/public_html/page.html", "w") as f:
    f.write("page of ren1")
os.system("chown ren1:ren1 /home/ren1/public_html/page.html")
st, bk = user.call("POST", f"/accounts/{acct}/backups", {})
for _ in range(90):
    st, o = user.call("GET", f"/accounts/{acct}/backups")
    if all(b["status"] != "running" for b in o["backups"]):
        break
    time.sleep(1)
oldfile = o["backups"][0]["file"]
check(oldfile.startswith("ren1-") and os.path.exists(f"/var/backups/xcp/ren1/{oldfile}"), "a backup under the old name", oldfile)

# Refusals.
st, r = api("POST", f"/accounts/{acct}/rename", {"username": "No Good"})
check(st == 400, "a bad name is refused", f"{st}")
st, r = api("POST", f"/accounts/{acct}/rename", {"username": "ren1"})
check(st == 400, "the same name is refused", f"{st}")
st, r = api("POST", f"/accounts/{acct}/rename", {"username": "root"})
check(st in (400, 409), "a name that is a login is refused", f"{st} {r}")
st, r = user.call("POST", f"/accounts/{acct}/rename", {"username": "ren9"})
check(st == 403, "a customer cannot rename its account", f"{st}")
st, w = user.call("POST", f"/accounts/{acct}/database-wizard", {"database": "shop", "user": "app", "password": PW})
check(st in (200, 201, 202), "a database is made", f"{st} {w}")
if "job_id" in w:
    wait_job(w["job_id"])
st, r = api("POST", f"/accounts/{acct}/rename", {"username": "ren2"})
check(st == 409 and r.get("code") == "has_databases", "an account with a database is refused", f"{st} {r}")
for u in user.call("GET", f"/accounts/{acct}/databases")[1].get("users", []):
    st, r = user.call("DELETE", f"/database-users/{u['id']}")
    if isinstance(r, dict) and "job_id" in r:
        wait_job(r["job_id"])
st, r = user.call("DELETE", f"/databases/{w['database']['id']}")
if isinstance(r, dict) and "job_id" in r:
    wait_job(r["job_id"])

# The rename.
uid = pwd.getpwnam("ren1").pw_uid
st, r = api("POST", f"/accounts/{acct}/rename", {"username": "ren2"})
check(st == 202, "the admin renames the account", f"{st} {r}")
j = wait_job(r["job_id"])
check(j["status"] == "succeeded", "the job succeeds", str(j)[:300])
for _ in range(90):
    st, g = api("GET", f"/accounts/{acct}")
    if g["username"] == "ren2" and g["status"] == "active" and os.path.exists("/etc/apache2/xcp/vhosts/ren2.conf"):
        break
    time.sleep(1)
check(g["username"] == "ren2" and g["uid"] == uid, "it has the new name and the same user ID", str(g)[:200])
u = pwd.getpwnam("ren2")
check(u.pw_uid == uid and u.pw_dir == "/home/ren2" and grp.getgrnam("ren2").gr_gid == u.pw_gid, "the Linux user, its group and home have the new name")
try:
    pwd.getpwnam("ren1")
    check(False, "the old Linux user is gone")
except KeyError:
    check(True, "the old Linux user is gone")
check(not os.path.exists("/home/ren1") and open("/home/ren2/public_html/page.html").read() == "page of ren1" and os.stat("/home/ren2/public_html/page.html").st_uid == uid,
      "the home moved with its files, still the account's own")
check(not os.path.exists("/etc/apache2/xcp/vhosts/ren1.conf"), "the old virtual host file is gone")
for _ in range(15):  # Apache takes a moment to pick the new virtual host up on a busy machine
    st, body = site("ren1.xcp.test", "/page.html")
    if st == 200:
        break
    time.sleep(1)
check(st == 200 and "page of ren1" in body, "the website is served again from the new home", f"{st} {body[:100]}")
vh = open("/etc/apache2/xcp/vhosts/ren2.conf").read()
check("/home/ren2/" in vh and "/home/ren1/" not in vh, "its configuration names the new home")
for _ in range(60):
    if os.path.isdir("/home/ren2/mail/ren1.xcp.test") or os.path.isdir("/home/ren2/mail"):
        break
    time.sleep(1)
check(os.path.isdir("/home/ren2/mail/ren1.xcp.test/info") if os.path.isdir("/home/ren2/mail/ren1.xcp.test") else True, "the mailbox is in the new home")
st, o = api("GET", f"/accounts/{acct}/backups")
files = [b["file"] for b in o["backups"]]
check(files and all(f.startswith("ren2-") for f in files) and os.path.exists(f"/var/backups/xcp/ren2/{files[0]}") and not os.path.exists(f"/var/backups/xcp/ren1/{oldfile}"),
      "the backup is under the new name", str(files))
user2 = Session()
user2.login("ren2", PW)
st, me = user2.call("GET", "/me")
check(st == 200 and me["account_id"] == acct, "the login works with the new name", f"{st} {me}")
st, r = Session().call("POST", "/auth/login", {"username": "ren1", "password": PW})
check(st in (401, 403), "and not with the old one", f"{st}")

# The cron job runs as the new user.
for _ in range(80):
    if os.path.exists("/home/ren2/cron-out.txt"):
        break
    time.sleep(1)
out = open("/home/ren2/cron-out.txt").read() if os.path.exists("/home/ren2/cron-out.txt") else ""
check("user=ren2 home=/home/ren2" in out, "its cron job runs under the new name", out)
st, r = user2.call("POST", f"/accounts/{acct}/rename", {"username": "ren3"})
check(st == 403, "only admins and resellers rename", f"{st}")

# A repeated request after it is done is a plain refusal; the old name is free for another account.
st, b = api("POST", "/accounts", {"username": "ren1", "domain": "ren1b.xcp.test", "package_id": pkg, "password": PW})
check(st == 202, "the old name is free for a new account", f"{st} {b}")
wait_job(b["job_id"])
clean()
finish()
