#!/usr/bin/env python3
"""End-to-end test of the repair of mailbox permissions (ADM-MAIL-10, ADR-0086),
run as root on a server where XCP is installed: mail files given to the wrong
owner and wrong modes (as a restore as root would leave them) are repaired to
the account's user and 0700/0600 for one account and for all; a link inside the
mail folder is not followed (the file it points to keeps its owner and mode);
the repaired mailbox still takes mail; a second run changes nothing; customers
are refused."""
import os, pwd, smtplib, stat, subprocess, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mail perms test password 1234"
DOMAIN = "mp1.xcp.test"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "mp1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mp1"})
            wait_job(t["job_id"])


def send(to):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = "friend@example.org", to, "permissions test"
    msg.set_content("Hello.\n")
    try:
        with smtplib.SMTP("127.0.0.1", 25, timeout=30) as s:
            s.send_message(msg)
        return None
    except smtplib.SMTPException as e:
        return e


def result(job):
    j = wait_job(job)
    return j.get("result") or {}


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "mp1", "domain": DOMAIN, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
owner = Session()
owner.login("mp1", PW)
st, o = owner.call("GET", f"/accounts/{acct}/mail")
dom = o["domains"][0]["id"]
st, r = owner.call("POST", f"/accounts/{acct}/mailboxes", {"domain_id": dom, "local": "info", "password": PW})
owner.wait_job(r["job_id"])
uid = pwd.getpwnam("mp1").pw_uid
check(send(f"info@{DOMAIN}") is None, "mail is accepted for the mailbox")
box = f"/home/mp1/mail/{DOMAIN}/info"
for _ in range(60):
    if os.path.isdir(box) and any(os.scandir(box)):
        break
    time.sleep(1)
check(os.path.isdir(box), "the mailbox folder exists", box)

# What a restore as root would leave: root's files with open modes, plus a link out of the folder.
os.makedirs(f"{box}/cur", exist_ok=True)
files = [f"{box}/cur/restored-1", f"{box}/cur/restored-2"]
for f in files:
    with open(f, "w") as fh:
        fh.write("Subject: restored\n\nx\n")
    os.chown(f, 0, 0)
    os.chmod(f, 0o666)
os.chown(f"{box}/cur", 0, 0)
os.chmod(f"{box}/cur", 0o755)
outside = "/root/xcp-mailperms-outside.txt"
with open(outside, "w") as fh:
    fh.write("not mail\n")
os.chmod(outside, 0o640)
link = f"{box}/cur/outside-link"
if os.path.lexists(link):
    os.remove(link)
os.symlink(outside, link)

st, r = api("POST", "/server/mail/repair-permissions", {"account_id": acct})
check(st == 202 and r.get("job_id"), "a repair is queued for the account", f"{st} {r}")
res = result(r["job_id"])
check(res.get("accounts") == 1 and res.get("fixed", 0) >= 3 and res.get("skipped", 0) >= 1, "it fixed the files and skipped the link", str(res))
for f in files:
    s = os.lstat(f)
    check(s.st_uid == uid and stat.S_IMODE(s.st_mode) == 0o600, f"{os.path.basename(f)} is the account's with mode 600", f"{s.st_uid} {oct(stat.S_IMODE(s.st_mode))}")
s = os.lstat(f"{box}/cur")
check(s.st_uid == uid and stat.S_IMODE(s.st_mode) == 0o700, "its folder is the account's with mode 700", f"{s.st_uid} {oct(stat.S_IMODE(s.st_mode))}")
s = os.lstat(outside)
check(s.st_uid == 0 and stat.S_IMODE(s.st_mode) == 0o640, "the file the link points to is untouched", f"{s.st_uid} {oct(stat.S_IMODE(s.st_mode))}")
check(os.path.islink(link), "and the link is still a link")

st, r = api("POST", "/server/mail/repair-permissions", {"account_id": acct})
res = result(r["job_id"])
check(res.get("fixed") == 0, "a second repair changes nothing", str(res))
st, r = api("POST", "/server/mail/repair-permissions", {"account_id": ""})
res = result(r["job_id"])
check(st == 202 and res.get("accounts", 0) >= 1 and res.get("failed", 1) == 0, "a repair of all accounts runs", f"{st} {res}")
check(send(f"info@{DOMAIN}") is None, "the mailbox still takes mail")
st, r = api("POST", "/server/mail/repair-permissions", {"account_id": "no-such-account"})
check(st == 404, "an unknown account is refused", f"{st}")
st, r = owner.call("POST", "/server/mail/repair-permissions", {"account_id": acct})
check(st == 403, "a customer cannot", f"{st}")

os.remove(link)
os.remove(outside)
clean()
finish()
