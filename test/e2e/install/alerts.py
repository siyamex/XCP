#!/usr/bin/env python3
"""End-to-end test of admin alerts (ADM-NOT-01, ADM-NOT-02, ADR-0044), run
as root on a server where XCP is installed: contacts are checked and keep
their secrets; a test message reaches a mailbox; a stopped service opens a
critical alert after two looks, which is mailed to the contact, and starting
it again resolves the alert, mailed too."""
import email, imaplib, ssl, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "alerts test password 12345"
DOMAIN = "alrt1.xcp.test"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def inbox(user, password):
    try:
        with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as m:
            m.login(user, password)
            m.select("INBOX")
            _, ids = m.search(None, "ALL")
            return [m.fetch(i, "(RFC822)")[1][0][1].decode(errors="replace") for i in ids[0].split()]
    except (imaplib.IMAP4.error, OSError):
        return []


def wait_for(subject, seconds=60):
    for _ in range(seconds):
        found = [m for m in inbox(f"ops@{DOMAIN}", PW) if subject in m]
        if found:
            return found[0]
        time.sleep(1)
    return None


def look():
    """One check, run now; waits for its job."""
    for _ in range(30):
        st, r = api("POST", "/server/alerts/check")
        if st == 202:
            return wait_job(r["job_id"])
        time.sleep(1)  # the scheduled one is running
    return {"status": "busy"}


def clean():
    st, cs = api("GET", "/server/alert-contacts")
    for c in (cs or {}).get("items", []):
        if c["name"].startswith("e2e "):
            api("DELETE", f"/server/alert-contacts/{c['id']}")
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "alrt1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "alrt1"})
            wait_job(t["job_id"])


clean()
st, before = api("GET", "/server/alerts/settings")
check(st == 200 and before["disk_percent"] >= 50, "the thresholds are readable", f"{st} {before}")

# A mailbox to receive the alerts.
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "alrt1", "domain": DOMAIN, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
user = Session()
user.login("alrt1", PW)
st, o = user.call("GET", f"/accounts/{a['id']}/mail")
st, r = user.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "ops", "password": PW})
user.wait_job(r.get("job_id", ""))

# Contacts: refused targets, secrets kept out of answers.
for body, field in (({"name": "e2e bad", "channel": "webhook", "url": "http://example.com/x", "enabled": True}, "url"),
                    ({"name": "e2e bad", "channel": "slack", "url": "https://example.com/x", "enabled": True}, "url"),
                    ({"name": "e2e bad", "channel": "telegram", "token": "nope", "chat": "1", "enabled": True}, "token")):
    st, e = api("POST", "/server/alert-contacts", body)
    check(st == 400 and field in str(e), f"a bad {body['channel']} contact is refused", f"{st} {e}")
st, hook = api("POST", "/server/alert-contacts", {"name": "e2e hook", "channel": "webhook", "url": "https://hooks.example.com/abc?key=topsecret", "secret": "hmac-secret", "kinds": ["disk_full"], "enabled": False})
check(st == 201 and "topsecret" not in str(hook) and "hmac-secret" not in str(hook), "a webhook contact is added; its secrets are not shown", f"{st} {hook}")
st, mail = api("POST", "/server/alert-contacts", {"name": "e2e ops", "channel": "email", "to": f"ops@{DOMAIN}", "enabled": True})
check(st == 201 and mail["hint"] == f"ops@{DOMAIN}", "an email contact is added", f"{st} {mail}")

st, r = api("POST", f"/server/alert-contacts/{mail['id']}/test")
j = wait_job(r["job_id"])
check(j["status"] == "succeeded", "the test message is sent", j.get("error", ""))
check(wait_for("Test: test message") is not None, "the test message arrives in the mailbox")

# A stopped service: an alert after two looks, mailed; resolved when it runs.
st, svcs = api("GET", "/server/services")
svcs = svcs.get("items", []) if isinstance(svcs, dict) else svcs
ftp = next((s for s in svcs if s["id"] == "ftp" and s["installed"]), None)
if not ftp:
    print("NOTE no FTP server here; the service alert is not tried")
else:
    looks = lambda: {j["id"] for j in api("GET", "/server/jobs?kind=alerts.check&limit=100")[1]["items"]}
    seen = looks()
    st, r = api("POST", "/server/services/ftp/stop")
    check(st == 200, "the FTP server is stopped", f"{st} {r}")
    look()
    st, o = api("GET", "/server/alerts")
    if len(looks() - seen) > 1:
        print("NOTE the panel's own five-minute look ran in between; 'one look opens no alert yet' is not tried")
    else:
        check(not any(x["kind"] == "service_down" and x["key"] == "ftp" for x in o["open"]), "one look opens no alert yet")
    look()
    st, o = api("GET", "/server/alerts")
    al = next((x for x in o["open"] if x["kind"] == "service_down" and x["key"] == "ftp"), None)
    check(al is not None and al["severity"] == "critical" and o["checked_at"], "the second look opens a critical alert", str(o["open"]))
    msg = wait_for("CRITICAL: Service ftp is not running")
    body = email.message_from_string(msg).get_payload(decode=True).decode() if msg else ""
    check("pure-ftpd" in body and "/alerts" in body and ":2443" not in body, "the alert is mailed to the contact, with the unit and a link", body)
    st, r = api("POST", "/server/services/ftp/start")
    check(st == 200, "the FTP server is started again", f"{st} {r}")
    look()
    st, o = api("GET", "/server/alerts")
    check(not any(x["key"] == "ftp" for x in o["open"]) and any(x["key"] == "ftp" for x in o["resolved"]), "starting it resolves the alert", str(o))
    check(wait_for("Resolved: Service ftp is not running") is not None, "the resolution is mailed too")

# Thresholds.
st, e = api("PUT", "/server/alerts/settings", dict(before, disk_percent=99))
check(st == 400, "a threshold out of range is refused", f"{st} {e}")
st, s = api("PUT", "/server/alerts/settings", dict(before, off=["update_available"]))
check(st == 200 and s["off"] == ["update_available"], "a check can be switched off", f"{st} {s}")
api("PUT", "/server/alerts/settings", before)

clean()
finish()
