#!/usr/bin/env python3
"""End-to-end test of email templates (ADM-UI-05, ADR-0047), run as root on a
server where XCP is installed: a reseller previews a text with sample values
and its brand, mails a test to itself, and its customer gets the "no HTTPS
certificate" notice, once, with the reseller's brand as signature."""
import datetime, email, imaplib, sqlite3, ssl, time, uuid

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "templates test password 1234"
DOMAIN = "etp1.xcp.test"
BOX = f"ops@{DOMAIN}"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def inbox():
    try:
        with imaplib.IMAP4_SSL("127.0.0.1", 993, ssl_context=insecure, timeout=30) as m:
            m.login(BOX, PW)
            m.select("INBOX")
            _, ids = m.search(None, "ALL")
            return [email.message_from_bytes(m.fetch(i, "(RFC822)")[1][0][1]) for i in ids[0].split()]
    except (imaplib.IMAP4.error, OSError):
        return []


def wait_for(subject_part, seconds=60):
    for _ in range(seconds):
        for msg in inbox():
            subj = str(email.header.make_header(email.header.decode_header(msg["Subject"])))
            if subject_part in subj:
                return subj, msg.get_payload(decode=True).decode()
        time.sleep(1)
    return None, ""


def terminate(names):
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in names:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


terminate(("etp1", "etc1"))
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "etp1", "domain": DOMAIN, "package_id": default, "password": PW})
wait_job(a["job_id"])
box_owner = Session()
box_owner.login("etp1", PW)
st, o = box_owner.call("GET", f"/accounts/{a['id']}/mail")
st, r = box_owner.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "ops", "password": PW})
box_owner.wait_job(r.get("job_id", ""))

# A reseller whose login mail goes to that mailbox, with its own brand.
st, rs = api("GET", "/resellers")
res = next((r for r in rs["items"] if r["username"] == "etr1"), None)
if not res:
    st, res = api("POST", "/resellers", {"username": "etr1", "password": PW, "email": BOX,
                                          "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
reseller = Session()
reseller.login("etr1", PW)
st, s = reseller.call("PUT", "/branding/settings", {"product_name": "ET Brand", "color": "", "footer": "ET support line", "login_message": "", "custom_css": ""})
check(st == 200, "the reseller sets its brand", f"{st} {s}")

st, p = reseller.call("POST", "/messages/preview", {"subject": "Hi {{username}} from {{product_name}}", "body": "Disk {{used}} of {{limit}}\n{{footer}}"})
check(st == 200 and p["subject"] == "Hi example from ET Brand" and p["body"] == "Disk 8.0 GiB of 10.0 GiB\nET support line", "a preview fills sample values and the brand", f"{st} {p}")
st, e = reseller.call("POST", "/messages/preview", {"subject": "x", "body": "{{password}}"})
check(st == 400, "an unknown variable is refused", f"{st} {e}")
tag = uuid.uuid4().hex[:8]
st, r = reseller.call("POST", "/messages/test", {"subject": f"Template {tag} for {{{{domain}}}}", "body": "Hello from {{product_name}}"})
check(st == 200 and r["sent_to"] == BOX, "a test goes to the reseller's own address", f"{st} {r}")
subj, body = wait_for(f"[test] Template {tag} for example.com")
check(subj is not None and "Hello from ET Brand" in body, "the test arrives", f"{subj} {body[:200]}")

st, notices = reseller.call("GET", "/messages/notices")
kinds = [n["kind"] for n in notices["items"]]
check("ssl_failed" in kinds and "ssl_expiring" in kinds, "the certificate notices are listed", str(kinds))
ssl_n = next(n for n in notices["items"] if n["kind"] == "ssl_failed")
check("{{product_name}}" in ssl_n["body"], "the built-in texts end with the brand", ssl_n["body"][-80:])

# The reseller's customer: its free certificate failed.
st, fl = reseller.call("GET", "/feature-lists")
st, pk = reseller.call("GET", "/packages")
rpkg = next((p for p in pk["items"] if p["name"] == "ET"), None)
if not rpkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, rpkg = reseller.call("POST", "/packages", {"name": "ET", "feature_list_id": fl["items"][0]["id"], "limits": limits})
st, c = reseller.call("POST", "/accounts", {"username": "etc1", "domain": "etc1.xcp.test", "package_id": rpkg["id"], "password": PW, "email": BOX})
check(st in (201, 202), "the reseller's customer, with an email address", f"{st} {c}")
wait_job(c["job_id"])

now = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.000000000Z")
db = sqlite3.connect("/var/lib/xcp/xcp.db", timeout=30)
db.execute("UPDATE domains SET ssl_status = 'failed', ssl_detail = 'the domain points to 203.0.113.9' WHERE name = 'etc1.xcp.test'")


def run_usage():
    jid = "e2e-" + uuid.uuid4().hex
    db.execute("INSERT INTO jobs (id, kind, payload, status, max_attempts, run_after, created_by, created_at) VALUES (?, 'messages.usage', '{}', 'queued', 1, ?, 'e2e', ?)", (jid, now, now))
    db.commit()
    return wait_job(jid)


j = run_usage()
check(j["status"] == "succeeded", "the hourly notice job runs", str(j))
subj, body = wait_for("No HTTPS certificate for etc1.xcp.test")
check(subj is not None and "points to 203.0.113.9" in body and body.rstrip().endswith("-- \nET Brand\nET support line"), "the customer gets the notice, signed with the reseller's brand", f"{subj} {body[-200:]}")
run_usage()
time.sleep(3)
count = sum(1 for m in inbox() if "No HTTPS certificate for etc1" in str(email.header.make_header(email.header.decode_header(m["Subject"]))))
check(count == 1, "only once", f"{count} notices")
db.close()

reseller.call("PUT", "/branding/settings", {"product_name": "", "color": "", "footer": "", "login_message": "", "custom_css": ""})
terminate(("etc1", "etp1"))
finish()
