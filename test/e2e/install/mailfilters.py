#!/usr/bin/env python3
"""End-to-end test of mailbox filters (USR-MAIL-07), run as root on a server
where XCP, Postfix and Dovecot are installed. Messages are handed to Dovecot
over LMTP, so the mailbox's own Sieve script is what is tested: rules move,
copy, mark read and delete; a script written by hand works; one that does
not compile is refused with sievec's message; removing them removes the
script; a script the user wrote by hand is left alone."""
import imaplib, os, pwd, smtplib, ssl, time
from email.message import EmailMessage

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "filters test password 1234"
DOMAIN = "flt1.xcp.test"
ADDR = "info@" + DOMAIN
LMTP = "/var/spool/postfix/private/dovecot-lmtp"
SCRIPT = f"/home/flt1/mail/{DOMAIN}/info/.dovecot.sieve"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def deliver(subject, sender="someone@example.org", body="hello\n", extra=None):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = sender, ADDR, subject
    for k, v in (extra or {}).items():
        msg[k] = v
    msg.set_content(body)
    with smtplib.LMTP(LMTP) as s:
        s.sendmail(sender, [ADDR], msg.as_bytes())


def folder(name):
    """(subject, seen) of each message, or None when the folder does not exist."""
    for attempt in range(2):
        try:
            with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as m:
                m.login(ADDR, PW)
                st, _ = m.select(f'"{name}"', readonly=True)
                if st != "OK":
                    return None
                _, ids = m.search(None, "ALL")
                out = []
                for i in ids[0].split():
                    _, data = m.fetch(i, "(FLAGS BODY.PEEK[HEADER.FIELDS (SUBJECT)])")
                    out.append((data[0][1].decode(errors="replace").strip(), b"\\Seen" in data[0][0]))
                return out
        except (imaplib.IMAP4.abort, OSError):
            time.sleep(1)
    return None


def where(subject):
    out = {}
    for f in ("INBOX", "Work/Invoices", "Archive"):
        for s, seen in folder(f) or []:
            if subject in s:
                out[f] = seen
    return out


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "flt1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "flt1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, a = api("POST", "/accounts", {"username": "flt1", "domain": DOMAIN, "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(a["job_id"])
user = Session()
user.login("flt1", PW)
st, o = user.call("GET", f"/accounts/{a['id']}/mail")
st, r = user.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "info", "password": PW})
user.wait_job(r["job_id"])
mbx = r["id"]

rules = {"raw": "", "rules": [
    {"name": "Invoices", "any": False, "action": "move", "folder": "Work/Invoices", "stop": True,
     "conditions": [{"field": "from", "header": "", "op": "contains", "value": "billing@"}, {"field": "subject", "header": "", "op": "matches", "value": "Invoice *"}]},
    {"name": "Newsletters", "any": True, "action": "read", "folder": "", "stop": False,
     "conditions": [{"field": "header", "header": "List-Id", "op": "contains", "value": "news"}]},
    {"name": "Copies", "any": False, "action": "copy", "folder": "Archive", "stop": False,
     "conditions": [{"field": "body", "header": "", "op": "contains", "value": "keep a copy"}]},
    {"name": "Junk words", "any": False, "action": "delete", "folder": "", "stop": True,
     "conditions": [{"field": "subject", "header": "", "op": "contains", "value": "lottery"}]},
]}
st, f = user.call("PUT", f"/mailboxes/{mbx}/filters", rules)
check(st == 202 and len(f["rules"]) == 4, "the user saves four rules", f"{st} {f}")
check(wait_job(f["job_id"])["status"] == "succeeded", "they are applied")
u = pwd.getpwnam("flt1")
check(os.path.exists(SCRIPT) and os.stat(SCRIPT).st_uid == u.pw_uid and oct(os.stat(SCRIPT).st_mode & 0o777) == "0o600", "the mailbox's script belongs to the account", SCRIPT)

deliver("Invoice 42", sender="billing@shop.example")
deliver("Invoice 43", sender="friend@example.org")
deliver("Weekly news", extra={"List-Id": "<news.example.org>"})
deliver("Hello", body="please keep a copy of this\n")
deliver("You won the lottery")
time.sleep(2)
check(where("Invoice 42") == {"Work/Invoices": False}, "both conditions: moved to Work/Invoices", str(where("Invoice 42")))
check(where("Invoice 43") == {"INBOX": False}, "one condition only: stays in the inbox", str(where("Invoice 43")))
check(where("Weekly news") == {"INBOX": True}, "a list header: kept, marked read", str(where("Weekly news")))
check(where("Hello") == {"INBOX": False, "Archive": False}, "the body: a copy in Archive", str(where("Hello")))
check(where("lottery") == {}, "a subject word: deleted", str(where("lottery")))

# Rules for all mailboxes of the account run first (ADR-0252).
wide = {"raw": "", "rules": [{"name": "All", "any": False, "action": "move", "folder": "Archive", "stop": True, "conditions": [{"field": "subject", "header": "", "op": "contains", "value": "Invoice 77"}]}]}
st, f = user.call("PUT", f"/accounts/{a['id']}/mail/filters", wide)
check(st == 202 and wait_job(f["job_id"])["status"] == "succeeded", "a rule for all mailboxes", f"{st} {f}")
deliver("Invoice 77", sender="billing@shop.example")
deliver("Invoice 78", sender="billing@shop.example")
time.sleep(2)
check(where("Invoice 77") == {"Archive": False} and where("Invoice 78") == {"Work/Invoices": False}, "it runs before the mailbox's own, which still work", f"{where('Invoice 77')} {where('Invoice 78')}")
st, r = user.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "second", "password": PW})
user.wait_job(r["job_id"])
check("Invoice 77" in open(SCRIPT.replace("/info/", "/second/")).read(), "a new mailbox gets it too")
wait_job(user.call("PUT", f"/accounts/{a['id']}/mail/filters", {"raw": "", "rules": []})[1]["job_id"])

st, f = user.call("PUT", f"/mailboxes/{mbx}/filters", {"raw": "require [\"fileinto\"];\nif header :contains \"subject\" \"x\" { nope; }\n", "rules": []})
check(st == 400 and "compile" in str(f) and "nope" in str(f), "a script that does not compile is refused with the reason", f"{st} {f}")
st, f = user.call("PUT", f"/mailboxes/{mbx}/filters", {"raw": "x" * (70 << 10), "rules": []})
check(st == 400, "so is one over 64 KB", f"{st}")
st, f = user.call("PUT", f"/mailboxes/{mbx}/filters", {"raw": "require [\"fileinto\", \"mailbox\"];\nif header :contains \"subject\" \"raw\" { fileinto :create \"Archive\"; }\n", "rules": []})
check(st == 202 and f["raw"] and not f["rules"], "a script by hand is saved", f"{st} {f}")
wait_job(f["job_id"])
deliver("raw test")
time.sleep(2)
check(where("raw test") == {"Archive": False}, "and works", str(where("raw test")))
check("Managed by XCP" in open(SCRIPT).read(), "with XCP's header line")

other = Session()
st, _ = other.call("GET", f"/mailboxes/{mbx}/filters")
check(st == 401, "signed out, nothing", f"{st}")

st, f = user.call("PUT", f"/mailboxes/{mbx}/filters", {"raw": "", "rules": []})
wait_job(f["job_id"])
check(not os.path.exists(SCRIPT), "no filters: the script is gone")
as_user("flt1", SCRIPT, "keep;\n")
st, s2 = user.call("PUT", f"/mailboxes/{mbx}/spam", {"enabled": True, "threshold": 7, "action": "junk", "allow": [], "block": []})
wait_job(s2["job_id"])
check(os.path.exists(SCRIPT) and open(SCRIPT).read() == "keep;\n", "a script the user wrote is left alone by other changes")

st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "flt1"})
wait_job(t["job_id"])
finish()
