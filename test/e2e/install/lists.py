#!/usr/bin/env python3
"""End-to-end test of mailing lists (USR-MAIL-14, ADM-MAIL-13, ADR-0117), run as root on a server where XCP is installed
with --mailing-lists. A customer makes a list on its domain through the API; the real Mailman 3 holds it. A message sent to the
list address over SMTP is accepted by Postfix, handed to Mailman and delivered to a subscribed mailbox through Dovecot, with the
list's headers; an address that is not subscribed gets nothing; settings change what Mailman does with a post from a stranger;
unsubscribing and deleting a list take effect, and the account's lists go with it when it is terminated."""
import imaplib, smtplib, ssl, subprocess, time
from email.message import EmailMessage

from xcpe2e import Session, admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
PW = "lists e2e password 1234"
DOMAIN = "lst1.xcp.test"
insecure = ssl.create_default_context()
insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE


def send(to, subject, sender="stranger@example.org", body="Hello list.\n"):
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = sender, to, subject
    msg.set_content(body)
    try:
        with smtplib.SMTP("127.0.0.1", 25, timeout=30) as c:
            c.send_message(msg)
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


def wait_for(subject, user="member1@" + DOMAIN, seconds=40):
    for _ in range(seconds * 2):
        msgs = inbox(user, PW)
        if isinstance(msgs, list):
            found = [m for m in msgs if subject in m]
            if found:
                return found[0]
        time.sleep(0.5)
    return None


def clean():
    st, ex = api("GET", "/accounts?limit=500")
    for a in ex["items"]:
        if a["username"] == "lst1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "lst1"})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "LstPkg":
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "lst-ft":
            api("DELETE", f"/feature-lists/{f['id']}")


clean()
try:
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    st, fls = api("GET", "/feature-lists")
    feats = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
    st, fl = api("POST", "/feature-lists", {"name": "lst-ft", "features": sorted(set(feats) | {"mailing_lists"})})
    check(st == 201, "a feature list with mailing lists", f"{st} {fl}")
    st, pkg = api("POST", "/packages", {"name": "LstPkg", "feature_list_id": fl["id"], "limits": base["limits"]})
    st, a = api("POST", "/accounts", {"username": "lst1", "domain": DOMAIN, "package_id": pkg["id"], "password": PW})
    wait_job(a["job_id"])
    acct = a["id"]
    user = Session()
    user.login("lst1", PW)
    st, o = user.call("GET", f"/accounts/{acct}/mail")
    dom = o["domains"][0]["id"]
    for local in ("member1", "member2"):
        st, r = user.call("POST", f"/accounts/{acct}/mailboxes", {"domain_id": dom, "local": local, "password": PW})
        user.wait_job(r.get("job_id", ""))

    st, ov = user.call("GET", f"/accounts/{acct}/lists")
    check(st == 200 and ov["available"] and ov["domains"] == [DOMAIN] and ov["lists"] == [], "the overview says Mailman is there", f"{st} {ov}")
    st, l = user.call("POST", f"/accounts/{acct}/lists", {"name": "news", "domain": DOMAIN, "owner": f"member2@{DOMAIN}", "description": "E2E news"})
    check(st == 201 and l["address"] == f"news@{DOMAIN}" and l["owners"] == [f"member2@{DOMAIN}"], "a list is made", f"{st} {l}")
    lid = l["id"]
    st, r = user.call("POST", f"/accounts/{acct}/lists", {"name": "member1", "domain": DOMAIN, "owner": f"member2@{DOMAIN}"})
    check(st == 409, "a list cannot take a mailbox's address", f"{st} {r}")
    st, r = user.call("POST", f"/accounts/{acct}/lists", {"name": "x-owner", "domain": DOMAIN, "owner": f"member2@{DOMAIN}"})
    check(st == 400, "nor a name Mailman uses for its own addresses", f"{st}")

    st, r = user.call("POST", f"/accounts/{acct}/lists/{lid}/members", {"email": f"member1@{DOMAIN}", "name": "Member One"})
    check(st == 204, "a subscriber is added", f"{st} {r}")
    st, r = user.call("POST", f"/accounts/{acct}/lists/{lid}/members", {"email": f"member1@{DOMAIN}"})
    check(st == 409, "the same address twice is refused", f"{st}")
    st, ms = user.call("GET", f"/accounts/{acct}/lists/{lid}/members")
    check(st == 200 and ms["total"] == 1 and ms["items"][0]["email"] == f"member1@{DOMAIN}", "the subscribers are listed", f"{st} {ms}")

    # Mail to the list: Postfix accepts the address, Mailman distributes, Dovecot delivers.
    time.sleep(1)
    err = send(f"news@{DOMAIN}", "first list post", sender=f"member1@{DOMAIN}")  # a subscriber may write to a members-only list
    check(err is None, "Postfix accepts mail for the list address", str(err))
    got = wait_for("first list post")
    check(got is not None and "list-id:" in got.lower() and "news.lst1.xcp.test" in got, "a subscriber gets the post, with the list's headers", (got or "")[:300])
    err = send(f"news-owner@{DOMAIN}", "to the owners", sender="someone@example.org")
    check(err is None, "the list's owner address is accepted too", str(err))
    got = wait_for("to the owners", user=f"member2@{DOMAIN}")
    check(got is not None, "and reaches the owner", "")
    err = send(f"nolist@{DOMAIN}", "to nowhere")
    check(isinstance(err, smtplib.SMTPRecipientsRefused), "an address that is no list and no mailbox is refused", str(err))

    # A stranger writes to a members-only list: Mailman rejects it, nothing is delivered.
    send(f"news@{DOMAIN}", "from a stranger")
    time.sleep(8)
    msgs = inbox(f"member1@{DOMAIN}", PW)
    check(isinstance(msgs, list) and not [m for m in msgs if "from a stranger" in m], "a post from a stranger to a members-only list is not distributed", "")
    st, r = user.call("PUT", f"/accounts/{acct}/lists/{lid}", {"posting": "anyone", "subscription": "moderate", "description": "Open news"})
    check(st == 200 and r["posting"] == "anyone" and r["subscription"] == "moderate" and r["description"] == "Open news", "the settings change", f"{st} {r}")
    send(f"news@{DOMAIN}", "stranger after opening")
    check(wait_for("stranger after opening") is not None, "once anyone may write, the stranger's post is distributed", "")

    # Archives (ADR-0158): off by default, so the posts so far were not kept; made public, a post is kept by Mailman's prototype archiver,
    # read by the agent, shown to the owner as written and to anyone with addresses masked; private again, the public page knows nothing.
    check(l["archive"] == "never", "a new list keeps no archive", l.get("archive", ""))
    st, pg = user.call("GET", f"/accounts/{acct}/lists/{lid}/archive")
    check(st == 200 and pg["total"] == 0, "so nothing was archived", f"{st} {pg}")
    st, r = user.call("PUT", f"/accounts/{acct}/lists/{lid}", {"archive": "public"})
    check(st == 200 and r["archive"] == "public", "the archive is made public", f"{st} {r}")
    rest = open("/etc/xcp/secrets/mailman-rest").read().strip()
    cfg = subprocess.run(["curl", "-s", "-u", rest, f"http://127.0.0.1:8001/3.1/lists/news@{DOMAIN}/config"], capture_output=True, text=True).stdout
    check('"archive_policy": "public"' in cfg, "Mailman archives the list", cfg[:200])
    send(f"news@{DOMAIN}", "archived post", sender=f"member1@{DOMAIN}", body="Tickets: write to carol@example.com today.\n")
    wait_for("archived post")
    pg = {"total": 0}
    for _ in range(60):
        st, pg = user.call("GET", f"/accounts/{acct}/lists/{lid}/archive")
        if st == 200 and pg["total"] >= 1:
            break
        time.sleep(0.5)
    maildir = subprocess.run(["ls", "-laR", f"/var/lib/mailman3/archives/prototype/news@{DOMAIN}"], capture_output=True, text=True)
    check(st == 200 and pg["total"] == 1 and pg["items"][0]["subject"].endswith("archived post") and f"member1@{DOMAIN}" in pg["items"][0]["from"],
          "the post is in the archive the owner reads", f"{st} {pg} {maildir.stdout[:400]} {maildir.stderr[:200]}")
    key = pg["items"][0]["key"] if pg.get("items") else "x"
    st, m = user.call("GET", f"/accounts/{acct}/lists/{lid}/archive/{key}")
    check(st == 200 and "carol@example.com" in m.get("text", ""), "and its text, as written", f"{st} {m}")
    anon = Session()
    st, pub = anon.call("GET", f"/archives/news@{DOMAIN}")
    check(st == 200 and pub["total"] == 1 and pub["items"][0]["from"] == f"m…@{DOMAIN}", "anyone reads the public archive, the sender masked", f"{st} {pub}")
    st, pm = anon.call("GET", f"/archives/news@{DOMAIN}/{key}")
    check(st == 200 and "carol@" not in pm.get("text", "") and "c…@example.com" in pm.get("text", ""), "and the post, addresses masked", f"{st} {pm}")
    st, r = user.call("PUT", f"/accounts/{acct}/lists/{lid}", {"archive": "private"})
    st, pub = anon.call("GET", f"/archives/news@{DOMAIN}")
    check(st == 404, "a private archive is not public", f"{st}")

    st, r = user.call("DELETE", f"/accounts/{acct}/lists/{lid}/members?email=member1@{DOMAIN}")
    check(st == 204, "a subscriber is removed", f"{st}")
    send(f"news@{DOMAIN}", "after unsubscribing")
    time.sleep(8)
    msgs = inbox(f"member1@{DOMAIN}", PW)
    check(isinstance(msgs, list) and not [m for m in msgs if "after unsubscribing" in m], "and gets nothing more", "")

    # Another customer cannot see or touch it; an unauthenticated call is refused.
    st, r = Session().call("GET", f"/accounts/{acct}/lists")
    check(st in (401, 403), "it needs a sign-in", f"{st}")

    st, r = user.call("DELETE", f"/accounts/{acct}/lists/{lid}")
    check(st == 204, "the list is deleted", f"{st}")
    time.sleep(2)
    err = send(f"news@{DOMAIN}", "to a deleted list")
    check(isinstance(err, smtplib.SMTPRecipientsRefused), "its address is refused afterwards", str(err))

    # Termination takes the lists along.
    st, l2 = user.call("POST", f"/accounts/{acct}/lists", {"name": "keep", "domain": DOMAIN, "owner": f"member2@{DOMAIN}"})
    st, t = api("POST", f"/accounts/{acct}/terminate", {"confirm": "lst1"})
    wait_job(t["job_id"])
    time.sleep(2)
    listed = subprocess.run(["curl", "-s", "-u", open("/etc/xcp/secrets/mailman-rest").read().strip(), "http://127.0.0.1:8001/3.1/lists"], capture_output=True, text=True).stdout
    check("keep@" + DOMAIN not in listed and "news@" + DOMAIN not in listed, "a terminated account's lists are gone from Mailman", listed[:300])
finally:
    clean()
finish()
