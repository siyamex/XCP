#!/usr/bin/env python3
"""End-to-end test of the bulk import of mailboxes and forwarders from CSV
(USR-MAIL-15, ADR-0072), run as root on a server where XCP is installed:
a text with a mistake makes nothing; a good one makes every mailbox and
forwarder; the mailboxes take mail and can be signed in to with the given
and the made passwords; the forwarders forward and reject; a sub-user needs
the email area."""
import imaplib, smtplib, ssl, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mail import test password 1234"
DOMAIN = "mi1.xcp.test"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def send(to, subject):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = "someone@example.org", to, subject
    msg.set_content("Hello from the XCP mail import test.\n")
    try:
        with smtplib.SMTP("127.0.0.1", 25, timeout=30) as s:
            s.send_message(msg)
        return None
    except smtplib.SMTPException as e:
        return e


def inbox(user, password):
    try:
        with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as m:
            m.login(user, password)
            m.select("INBOX")
            _, ids = m.search(None, "ALL")
            out = []
            for i in ids[0].split():
                _, data = m.fetch(i, "(RFC822)")
                out.append(data[0][1].decode(errors="replace"))
            return out
    except (imaplib.IMAP4.error, OSError) as e:
        return e


def wait_for(user, password, subject, seconds=30):
    for _ in range(seconds * 2):
        msgs = inbox(user, password)
        if isinstance(msgs, list) and any(subject in m for m in msgs):
            return True
        time.sleep(0.5)
    return False


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "mi1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mi1"})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "mi1", "domain": DOMAIN, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("mi1", PW)


def do_import(text, dry=False):
    st, r = owner.call("POST", f"/accounts/{A1}/mail/import", {"csv": text, "dry_run": dry})
    return st, r


def mail():
    return owner.call("GET", f"/accounts/{A1}/mail")[1]


GIVEN = "a given import password 77"
good = "\n".join([
    "type,address,password,quota_mb,to,reject",
    f"mailbox,Anna@{DOMAIN},{GIVEN},200,,",
    f"mailbox,bob@{DOMAIN},,,,",
    f"forwarder,sales@{DOMAIN},,,anna@{DOMAIN};outside@example.net,",
    f"forwarder,old@{DOMAIN},,,,This address is not used any more",
])

# A mistake anywhere makes nothing.
bad = good + f"\nmailbox,anna@{DOMAIN},{GIVEN},,,\nmailbox,x@not-ours.example,{GIVEN},,,"
st, r = do_import(bad)
check(st == 200 and not r["applied"] and r["errors"] == 2, "a text with mistakes is not applied", f"{st} {str(r)[:300]}")
errs = {x["address"]: x["error"] for x in r["rows"] if x["status"] == "error"}
check(any("exists already" in e for e in errs.values()) and any("not one of the account's domains" in e for e in errs.values()), "each mistake is named on its row", str(errs))
check(all(not x.get("password") for x in r["rows"]), "and no password is shown for what was not made")
check(not mail()["mailboxes"] and not mail()["forwarders"], "nothing was made")

# A dry run reports and changes nothing.
st, r = do_import(good, dry=True)
check(st == 200 and not r["applied"] and r["dry_run"] and r["errors"] == 0 and r["mailboxes"] == 2 and r["forwarders"] == 2, "a dry run of a good text", f"{st} {str(r)[:300]}")
check(not mail()["mailboxes"], "makes nothing")

# The real import.
st, r = do_import(good)
check(st == 200 and r["applied"] and r["errors"] == 0 and r["job_id"], "the good text is applied", f"{st} {str(r)[:300]}")
wait_job(r["job_id"])
rows = {x["address"]: x for x in r["rows"]}
made = rows[f"bob@{DOMAIN}"]["password"]
check(len(made) >= 20 and not rows[f"anna@{DOMAIN}"].get("password"), "the mailbox without a password has one that is shown", made[:3] + "...")
o = mail()
check(sorted(m["address"] for m in o["mailboxes"]) == [f"anna@{DOMAIN}", f"bob@{DOMAIN}"] and len(o["forwarders"]) == 2, "the account has them", str(o)[:200])
anna = next(m for m in o["mailboxes"] if m["address"].startswith("anna"))
check(anna["quota_mb"] == 200, "with the quota that was given", str(anna))

# They work: mail arrives, and both passwords open the mailboxes.
check(send(f"anna@{DOMAIN}", "to anna") is None and wait_for(f"anna@{DOMAIN}", GIVEN, "to anna"), "mail to the first mailbox arrives, and its given password opens it")
check(send(f"bob@{DOMAIN}", "to bob") is None and wait_for(f"bob@{DOMAIN}", made, "to bob"), "mail to the second arrives, and the made password opens it")
check(isinstance(inbox(f"bob@{DOMAIN}", made + "x"), Exception), "a wrong password does not")
check(send(f"sales@{DOMAIN}", "to sales") is None and wait_for(f"anna@{DOMAIN}", GIVEN, "to sales"), "a forwarder passes mail on to a mailbox")
err = send(f"old@{DOMAIN}", "to old")
check(isinstance(err, smtplib.SMTPRecipientsRefused) and "not used any more" in str(err), "a rejecting forwarder refuses with its message", str(err))

# Repeating it makes nothing more: every address exists now.
st, r = do_import(good)
check(st == 200 and not r["applied"] and r["errors"] == 4, "importing it again is refused row by row", f"{st} {r.get('errors')}")

# Formats: semicolons and a byte-order mark, as a spreadsheet saves them.
st, r = do_import("﻿address;password\ncarl@" + DOMAIN + ";" + GIVEN + "\n", dry=True)
check(st == 200 and r["errors"] == 0 and r["mailboxes"] == 1, "a file saved with semicolons and a byte-order mark is read", f"{st} {str(r)[:200]}")
st, r = do_import("address,pasword\nx@" + DOMAIN + ",y", dry=True)
check(st == 400 and "password" in str(r), "a misspelled column is refused and the columns are named", f"{st} {str(r)[:200]}")

# A sub-user needs the email area.
st, m = owner.call("POST", f"/accounts/{A1}/team", {"name": "mailman", "password": PW, "permissions": ["email"]})
st, m2 = owner.call("POST", f"/accounts/{A1}/team", {"name": "dnsman", "password": PW, "permissions": ["dns"]})
for who, want in (("mi1.mailman", 200), ("mi1.dnsman", 403)):
    s = Session()
    s.login(who, PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("POST", f"/accounts/{A1}/mail/import", {"csv": f"address,password\nzed@{DOMAIN},{GIVEN}\n", "dry_run": True})
    check(st == want, f"{who} imports: {want}", f"{st}")

# Another account's owner cannot.
st, o2 = api("POST", "/accounts", {"username": "mi2", "domain": "mi2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("mi2", PW)
st, r = other.call("POST", f"/accounts/{A1}/mail/import", {"csv": f"address,password\nzed@{DOMAIN},{GIVEN}\n", "dry_run": True})
check(st in (403, 404), "another account's owner cannot", f"{st}")
api("POST", f"/accounts/{o2['id']}/terminate", {"confirm": "mi2"})

st, ev = api("GET", "/audit?action=mail.import&limit=10")
check(st == 200 and len(ev["items"]) >= 1 and made not in str(ev), "the import is in the audit log, without passwords", f"{st}")

clean()
finish()
