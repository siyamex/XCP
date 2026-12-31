#!/usr/bin/env python3
"""End-to-end test of mail that an account's programs send without signing in (ADR-0269), run as root on a server where XCP is installed: PHP's
mail(), the sendmail command and port 25 of this server count against the account's hourly limit together with its mailboxes, cannot send as another
customer or as the server, and are not signed with another customer's key. Delivery to other servers is held back: nothing leaves the machine."""
import glob, json, re, smtplib, socket, subprocess, time
from email.message import EmailMessage

from xcpe2e import admin, as_user, check, finish, site

x = admin()
PW = "mail abuse password 1234"
A, V = "mab1", "mab2"
AD, VD = "mab1.xcp.test", "mab2.xcp.test"
HOST = subprocess.run(["postconf", "-h", "myhostname"], capture_output=True, text=True).stdout.strip()


def sh(*cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def clean():
    for a in x.call("GET", "/accounts?limit=500")[1]["items"]:
        if a["username"] in (A, V):
            x.wait_job(x.call("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})[1]["job_id"])
    for p in x.call("GET", "/packages")[1]["items"]:
        if p["name"] == "Mail abuse":
            x.call("DELETE", f"/packages/{p['id']}")


def inbox(subject, secs=20):
    """The message with this subject in the victim's mailbox, or ''."""
    end = time.time() + secs
    while True:
        for f in glob.glob(f"/home/{V}/mail/{VD}/info/Maildir/*/*"):
            try:
                text = open(f, errors="replace").read()
            except (IsADirectoryError, FileNotFoundError):
                continue
            if f"Subject: {subject}\n" in text:
                return text
        if time.time() > end:
            return ""
        time.sleep(0.5)


def sendmail(subject, sender=None, to=f"info@{VD}", header=None, user=A):
    cmd = ["runuser", "-u", user, "--", "/usr/sbin/sendmail", "-i"] + (["-f", sender] if sender is not None else []) + ["--"] + to.split()
    return sh(*cmd, input=f"From: {header or sender or user}\nTo: {to}\nSubject: {subject}\n\nhello\n")


SMTP = """
import smtplib, sys
sender, to, subject, host = sys.argv[1:]
try:
    with smtplib.SMTP(host, 25, timeout=30) as s:
        s.sendmail(sender, to.split(), f"From: {sender or 'x@y.example'}\\r\\nTo: {to}\\r\\nSubject: {subject}\\r\\n\\r\\nhello\\r\\n")
    print("sent")
except smtplib.SMTPResponseException as e:
    print(e.smtp_code, e.smtp_error.decode())
except smtplib.SMTPException as e:
    print(e)
"""


def port25(subject, sender, to=f"info@{VD}", host="127.0.0.1", user=A):
    return sh("runuser", "-u", user, "--", "python3", "-c", SMTP, sender, to, subject, host).stdout.strip()


def return_path(text):
    m = re.search(r"^Return-Path: <(.*)>", text, re.M)
    return m.group(1) if m else None


def queue():
    """The account's messages in Postfix's queue."""
    return [q for q in map(json.loads, sh("postqueue", "-j").stdout.splitlines()) if q["sender"] == f"info@{AD}"]


def set_limit(n):
    limits["mail_per_hour"] = n
    st, r = x.call("PUT", f"/packages/{pkg['id']}", {"name": "Mail abuse", "feature_list_id": base["feature_list_id"], "limits": limits})
    check(st == 200, f"the package allows {n} an hour", f"{st} {r}")


clean()
base = next(p for p in x.call("GET", "/packages")[1]["items"] if p["name"] == "Default")
limits = dict(base["limits"], mail_per_hour=100)
st, pkg = x.call("POST", "/packages", {"name": "Mail abuse", "feature_list_id": base["feature_list_id"], "limits": limits})
ids = {}
for u, d, p in ((A, AD, pkg["id"]), (V, VD, base["id"])):
    st, a = x.call("POST", "/accounts", {"username": u, "domain": d, "package_id": p, "password": PW})
    check(x.wait_job(a["job_id"])["status"] == "succeeded", f"account {u} is made")
    ids[u] = a["id"]
    dom = x.call("GET", f"/accounts/{a['id']}/mail")[1]["domains"][0]["id"]
    st, r = x.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": dom, "local": "info", "password": PW})
    x.wait_job(r["job_id"])
sh("postconf", "-e", "defer_transports = smtp")
sh("postfix", "reload")
try:
    sh("postsuper", "-d", "ALL")
    # What sites do every day.
    as_user(A, f"/home/{A}/public_html/m.php", f"""<?php
echo mail('info@{VD}', 'php plain', "Guten Tag, hier ist die Rechnung.\\n.\\nViele Grüße\\n", "MIME-Version: 1.0\\r\\nContent-Type: text/plain; charset=utf-8") ? 'y' : 'n';
echo mail('info@{VD}', 'php own', 'hello', 'From: shop@{AD}', '-fshop@{AD}') ? 'y' : 'n';
echo mail('info@{VD}', 'php forged', 'hello', 'From: info@{VD}', '-finfo@{VD}') ? 'y' : 'n';
""")
    st, body = site(AD, "/m.php")
    check((st, body) == (200, "yyy"), "PHP's mail() takes the messages", f"{st} {body[:200]}")
    m = inbox("php plain")
    check(return_path(m) == f"{A}@{HOST}" and "Rechnung.\n.\nViele Grüße\n" in m and "from userid" in m, "a plain mail() arrives whole", m)
    m = inbox("php own")
    check(return_path(m) == f"shop@{AD}", "an address of the account's own domain is kept", m)
    check(re.search(rf"^DKIM-Signature:(.|\n\s)*\bd={AD}", m, re.M) is not None, "and signed with its own key", m)
    m = inbox("php forged")
    check(return_path(m) == f"{A}@{HOST}", "another customer's address is replaced by the account's name", m)
    check(m != "" and f"d={VD}" not in m, "and not signed with that customer's key", m)
    for subject, sender in (("as root", f"root@{HOST}"), ("no sender", ""), ("no domain", "root")):
        sendmail(subject, sender, header=f"info@{VD}")
        m = inbox(subject)
        check(return_path(m) == f"{A}@{HOST}" and f"d={VD}" not in m, f"sendmail {subject}: sent as the account", m)
    sendmail("outside", "me@gmail.example")
    check(return_path(inbox("outside")) == "me@gmail.example", "an address elsewhere is still allowed")
    sh("/usr/sbin/sendmail", "-i", "-f", f"root@{HOST}", f"info@{VD}", input="Subject: from the server\n\nhi\n")
    check(return_path(inbox("from the server")) == f"root@{HOST}", "the server's own mail goes as it is")
    # A recipient that does not exist: the bounce goes to the account's mailbox.
    sendmail("bounce me", f"info@{AD}", to=f"no-such-user@{VD}")
    end = time.time() + 20
    found = False
    while time.time() < end and not found:
        found = any("no-such-user" in open(f, errors="replace").read() for f in glob.glob(f"/home/{A}/mail/{AD}/info/Maildir/new/*"))
        time.sleep(0.5)
    check(found, "a wrong recipient is reported to the sender")

    # Port 25.
    ip = sh("hostname", "-I").stdout.split()[0]
    for host in ("127.0.0.1", "::1", ip):
        check(port25(f"own {host}", f"shop@{AD}", host=host) == "sent" and inbox(f"own {host}") != "", f"port 25 at {host}: the account's own address goes")
        for sender in (f"info@{VD}", f"info@shop.{VD}", f"root@{HOST}", ""):
            r = port25("forged", sender, host=host)
            check(r.startswith("550 5.7.1"), f"port 25 at {host} as '{sender}': refused", r)
    check(port25("header", f"shop@{AD}") == "sent", "one with an honest envelope")
    s = SMTP.replace("From: {sender or 'x@y.example'}", f"From: info@{VD}")
    r = sh("runuser", "-u", A, "--", "python3", "-c", s, f"shop@{AD}", f"info@{VD}", "forged header", "127.0.0.1").stdout.strip()
    m = inbox("forged header")
    check(r == "sent" and f"d={VD}" not in m, "a forged From line is not signed with that customer's key", r + m)
    # Close the socket right after the message: the kernel forgets whose it was, so it must not go.
    r = sh("runuser", "-u", A, "--", "python3", "-c", f"""
import socket, time
s = socket.create_connection(("127.0.0.1", 25))
s.recv(200)
for c in ("EHLO x", "MAIL FROM:<info@{VD}>", "RCPT TO:<info@{VD}>", "DATA"):
    s.sendall(c.encode() + b"\\r\\n"); time.sleep(0.3); s.recv(2000)
s.sendall(b"Subject: hit and run\\r\\n\\r\\nx\\r\\n.\\r\\n")
s.close()
""")
    check(r.returncode == 0 and inbox("hit and run", 5) == "", "a program that hangs up first gets nothing sent", r.stderr[-300:])
    check(inbox("forged", 0) == "", "none of the forged ones arrived")

    # The limit: port 25, sendmail and the mailbox count together.
    sh("systemctl", "restart", "xcp-mailpolicy")  # counts from nothing
    set_limit(4)
    check(port25("l1", f"info@{AD}", to=f"info@{VD} info@{AD}") == "sent", "port 25: 2 of 4")
    sendmail("l2", f"info@{AD}")
    check(inbox("l2") != "", "sendmail: 3 of 4")
    ctx = __import__("ssl")._create_unverified_context()
    with smtplib.SMTP("127.0.0.1", 587, timeout=30) as s:
        s.starttls(context=ctx)
        s.login(f"info@{AD}", PW)
        s.sendmail(f"info@{AD}", f"info@{VD}", "Subject: l3\r\n\r\nx")
    check(inbox("l3") != "", "the mailbox: 4 of 4")
    r = port25("l4", f"info@{AD}")
    check(r.startswith("450") and "hourly sending limit" in r, "port 25 is refused over the limit", r)
    for i in range(3):
        sendmail(f"late {i}", f"info@{AD}", to=f"info@{VD} someone@remote.invalid")
    end = time.time() + 20
    while time.time() < end and not (len(queue()) == 3 and all(q["queue_name"] == "deferred" for q in queue())):
        time.sleep(0.5)
    q = queue()
    check(len(q) == 3 and all("hourly sending limit" in str(r) for r in q for r in r["recipients"]), "sendmail over the limit waits in the queue", str(q)[:800])
    sendmail("other customer", f"info@{VD}", user=V)
    check(inbox("other customer") != "", "another account's mail is not held up by it")
    check(sh("runuser", "-u", "www-data", "--", "/usr/sbin/sendmail", f"info@{VD}", input="Subject: a service\n\nx\n").returncode == 0 and inbox("a service") != "", "nor is a service's")
    for _ in range(100):
        held = x.call("GET", f"/accounts/{ids[A]}/mail")[1].get("send_held", 0)
        if held:
            break
        time.sleep(1)
    check(held >= 3, "the mail page tells how many were held back", str(held))
    set_limit(100)
    sh("postqueue", "-f")
    check(all(inbox(f"late {i}") != "" for i in range(3)), "with room again the waiting mail goes")
    # Mail the admin puts back in the queue goes through once more.
    left = [q["queue_id"] for q in queue()]
    check(len(left) == 3, "mail for another server is held back by this test", str(queue())[:500])
    sh("postsuper", "-r", "ALL")
    sh("postqueue", "-f")
    time.sleep(5)
    q = queue()
    check(len(q) == 3 and all(e["queue_id"] not in left for e in q), "requeued mail is not lost", str(q)[:800])
    # Held by the admin.
    st, r = x.call("PUT", f"/accounts/{ids[A]}/mail-hold", {"reason": "e2e"})
    r = port25("held", f"info@{AD}")
    check(st == 204 and r.startswith("450") and "held" in r, "a held account sends nothing on port 25", f"{st} {r}")
    sendmail("held", f"info@{AD}")
    check(inbox("held", 4) == "", "nor with sendmail")
    # When the policy service is down, mail from outside still comes in, and programs' mail waits.
    sh("systemctl", "stop", "xcp-mailpolicy")
    with smtplib.SMTP("127.0.0.1", 25, timeout=60) as s:
        s.sendmail("someone@example.org", f"info@{VD}", "Subject: policy down\r\n\r\nx")
    check(inbox("policy down") != "", "mail comes in without the policy service")
    sh("systemctl", "start", "xcp-mailpolicy")
finally:
    sh("systemctl", "start", "xcp-mailpolicy")
    sh("postsuper", "-d", "ALL")
    sh("postconf", "-X", "defer_transports")
    sh("postfix", "reload")
    clean()
finish()
