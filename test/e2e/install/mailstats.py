#!/usr/bin/env python3
"""End-to-end test of the mail statistics (ADM-MAIL-08, ADR-0084), run as root
on a server where XCP is installed: mail delivered to a mailbox, mail refused for
an unknown address and a message a mailbox sends over submission appear, within
the minute the log is read, in the counts of the domain and its account and in
the busiest senders; customers cannot read them; the period is bounded."""
import smtplib, ssl, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mail stats test password 1234"
DOMAIN = "ms1.xcp.test"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def send(to, sender, port=25, login=None):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = sender, to, "statistics test"
    msg.set_content("Hello from the XCP mail statistics test.\n")
    try:
        with smtplib.SMTP("127.0.0.1", port, timeout=30) as s:
            if login:
                s.starttls(context=insecure)
                s.login(*login)
            s.send_message(msg)
        return None
    except smtplib.SMTPException as e:
        return e


def stats(days=7):
    st, r = api("GET", f"/server/mail/stats?days={days}")
    return st, r


def mine(r):
    return next((d for d in r.get("domains", []) if d["domain"] == DOMAIN), None)


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "ms1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "ms1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ms1", "domain": DOMAIN, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
owner = Session()
owner.login("ms1", PW)
st, o = owner.call("GET", f"/accounts/{acct}/mail")
dom = o["domains"][0]["id"]
st, r = owner.call("POST", f"/accounts/{acct}/mailboxes", {"domain_id": dom, "local": "info", "password": PW})
owner.wait_job(r["job_id"])
INFO = (f"info@{DOMAIN}", PW)

before = mine(stats()[1]) or {"sent": 0, "received": 0, "rejected": 0}
check(send(f"info@{DOMAIN}", "friend@example.org") is None, "mail to the mailbox is accepted")
check(send(f"info@{DOMAIN}", "friend2@example.org") is None, "and a second")
err = send(f"nobody@{DOMAIN}", "spammer@example.org")
check(isinstance(err, smtplib.SMTPRecipientsRefused), "mail to an unknown address is refused", str(err))
check(send(f"info@{DOMAIN}", f"info@{DOMAIN}", port=587, login=INFO) is None, "the mailbox sends a message to itself over submission")

# xcp-logd reads the log about once a minute.
got = None
for _ in range(180):
    st, r = stats()
    d = mine(r) if st == 200 else None
    if d and d["received"] - before["received"] >= 3 and d["rejected"] - before["rejected"] >= 1 and d["sent"] - before["sent"] >= 1:
        got = r
        break
    time.sleep(1)
check(got is not None, "the counts show the received, refused and sent mail", str(mine(stats()[1])))
if got:
    d = mine(got)
    check(d["account"] == "ms1" and d["account_id"] == acct, "under the domain's account", str(d))
    acc = next((x for x in got["accounts"] if x["account"] == "ms1"), None)
    check(acc is not None and acc["received"] == d["received"] and acc["sent"] == d["sent"], "and the account's own row", str(acc))
    top = next((s for s in got["top_senders"] if s["address"] == f"info@{DOMAIN}"), None)
    check(top is not None and top["sent"] >= 1 and top["account"] == "ms1", "the mailbox is among the busiest senders", str(got["top_senders"])[:300])
    check(not any(s["address"].endswith("@example.org") for s in got["top_senders"]), "and strangers are not", str(got["top_senders"])[:300])
    check(got["totals"]["received"] >= d["received"] and got["days"] == 7, "the totals include the domain", str(got["totals"]))

st, r = stats(14)
check(st == 200 and r["days"] == 14, "fourteen days work", f"{st}")
for days in (0, 15, -1):
    st, r = api("GET", f"/server/mail/stats?days={days}")
    check(st == (200 if days == 0 else 400), f"days={days}", f"{st}")
st, r = owner.call("GET", "/server/mail/stats")
check(st == 403, "a customer cannot read them", f"{st}")

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "ms1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "ms1"})
        wait_job(t["job_id"])
finish()
