#!/usr/bin/env python3
"""End-to-end test of ClamAV (ADM-MAIL-06) and the port 25 restriction
(ADM-MAIL-12), run as root on a server where XCP is installed: ClamAV is
installed switched off, turning it on starts freshclam and, once the
signatures came, clamd; mail carrying the EICAR test virus is refused while
clean mail arrives; only root and Postfix may connect to port 25 elsewhere,
with the firewall off too; everything goes back at the end."""
import os, smtplib, socket, subprocess, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mail security test password 1234"
DOMAIN = "msec1.xcp.test"
EICAR = r"X5O!P%@AP[4\PZX54(P^)7CC)7}$EICAR-STANDARD-ANTIVIRUS-TEST-FILE!$H+H*"
TEST_NET = "192.0.2.25"  # TEST-NET-1: nothing answers there


def active(unit):
    return subprocess.run(["systemctl", "is-active", unit], capture_output=True, text=True).stdout.strip()


def send(subject, attachment=None):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = "someone@example.org", f"info@{DOMAIN}", subject
    msg.set_content("Hello from the XCP mail security test.\n")
    if attachment:
        msg.add_attachment(attachment.encode(), maintype="application", subtype="octet-stream", filename="eicar.com")
    try:
        with smtplib.SMTP("127.0.0.1", 25, timeout=60) as s:
            s.send_message(msg)
        return None
    except smtplib.SMTPException as e:
        return e


def connect25(user):
    """How a connection to port 25 elsewhere ends for a user: refused (the
    rule), or timeout (let out; nothing answers on TEST-NET)."""
    code = ("import socket,sys\ns=socket.socket();s.settimeout(3)\n"
            f"try:\n s.connect(('{TEST_NET}',25));print('open')\n"
            "except ConnectionRefusedError:print('refused')\n"
            "except OSError as e:print('timeout' if 'timed out' in str(e) else 'other '+str(e))\n")
    args = ["python3", "-c", code] if user == "root" else ["runuser", "-u", user, "--", "python3", "-c", code]
    return subprocess.run(args, capture_output=True, text=True, timeout=30).stdout.strip()


# The account and mailbox.
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "msec1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "msec1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, acct = api("POST", "/accounts", {"username": "msec1", "domain": DOMAIN, "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(acct["job_id"])
user = Session()
user.login("msec1", PW)
st, o = user.call("GET", f"/accounts/{acct['id']}/mail")
st, mb = user.call("POST", f"/accounts/{acct['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "info", "password": PW})
user.wait_job(mb["job_id"])

# Port 25 (ADM-MAIL-12), with the firewall off.
st, fw = api("GET", "/server/firewall")
cfg = fw["config"]
check(cfg["smtp_only_mta"], "port 25 is for the mail server only from the start")
st, r = api("PUT", "/server/firewall", dict(cfg, enabled=False, smtp_only_mta=False))
wait_job(r["job_id"])
check(connect25("msec1") == "timeout", "switched off: a customer reaches port 25 elsewhere", connect25("msec1"))
st, r = api("PUT", "/server/firewall", dict(cfg, enabled=False, smtp_only_mta=True))
check(st == 200, "the admin restricts port 25", f"{st} {r}")
wait_job(r["job_id"])
check(connect25("msec1") == "refused", "a customer's program is refused", connect25("msec1"))
check(connect25("postfix") == "timeout" and connect25("root") == "timeout", "Postfix and root are let out")
ruleset = subprocess.run(["nft", "list", "table", "inet", "xcp"], capture_output=True, text=True).stdout
check("tcp dport 25" in ruleset and "chain input" not in ruleset, "only the SMTP rule is loaded", ruleset[-500:])
check("packets 0" not in subprocess.run(["nft", "list", "counter", "inet", "xcp", "smtp_blocked"], capture_output=True, text=True).stdout, "the refusals are counted")
check(send("local delivery still works") is None, "local SMTP still works")
st, r = api("PUT", "/server/firewall", cfg)
wait_job(r["job_id"])

# ClamAV (ADM-MAIL-06).
st, av = api("GET", "/server/mail/antivirus")
check(st == 200 and av["installed"] and not av["enabled"], "ClamAV is installed and off", str(av))
check(active("clamav-daemon") != "active" and active("clamav-freshclam") != "active", "its services are stopped")
st, before = api("GET", "/server/mail")
body = {k: v for k, v in before.items() if k != "has_relay_password"}
st, r = api("PUT", "/server/mail", dict(body, antivirus=True))
check(st == 202, "the admin turns ClamAV on", f"{st} {r}")
wait_job(r["job_id"])
conf = open("/etc/rspamd/local.d/antivirus.conf").read()
check("clamav {" in conf and 'action = "reject"' in conf, "Rspamd scans with ClamAV", conf)
check(active("clamav-freshclam") == "active", "freshclam runs")
av = {}
for _ in range(120):  # the first signatures: a few hundred MB
    st, av = api("GET", "/server/mail/antivirus")
    if av.get("version", 0) > 0 and av.get("running"):
        break
    time.sleep(5)
check(av.get("version", 0) > 0 and av.get("signatures", 0) > 100000, "the signatures came", str(av))
for _ in range(60):  # clamd loads them
    if os.path.exists("/var/run/clamav/clamd.ctl") and active("clamav-daemon") == "active":
        break
    time.sleep(3)
check(active("clamav-daemon") == "active" and os.path.exists("/var/run/clamav/clamd.ctl"), "clamd runs")
time.sleep(5)
err = send("a virus", EICAR)
check(isinstance(err, smtplib.SMTPException) and "virus" in str(err).lower(), "mail with a virus is refused", str(err))
check(send("clean mail") is None, "clean mail is accepted")

st, r = api("PUT", "/server/mail", dict(body, antivirus=False))
wait_job(r["job_id"])
check("clamav {" not in open("/etc/rspamd/local.d/antivirus.conf").read(), "turned off: Rspamd does not scan")
check(active("clamav-daemon") != "active" and active("clamav-freshclam") != "active", "and ClamAV stops")

st, t = api("POST", f"/accounts/{acct['id']}/terminate", {"confirm": "msec1"})
wait_job(t["job_id"])
finish()
