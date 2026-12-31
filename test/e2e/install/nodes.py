#!/usr/bin/env python3
"""The panel's side of the node end-to-end test (ADR-0119), run as root on the controller by nodes.sh in phases. nodes.sh runs a second
container as the node, hands its address to phase "add", copies the bundle to the node and installs it there with --node, and checks what the
node holds with docker exec. Phases: add NODEIP | account | down | up | move | moveback | finish."""
import json, os, subprocess, sys, time

from xcpe2e import Session, admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
PW = "node e2e password 1234"
phase = sys.argv[1]
NODEIP = sys.argv[2] if len(sys.argv) > 2 else ""


def sh(*cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def node():
    st, l = api("GET", "/server/nodes")
    return next((n for n in l["items"] if n["name"] == "E2E node"), None)


def acct(name):
    st, ex = api("GET", "/accounts?limit=500")
    return next((a for a in ex["items"] if a["username"] == name), None)


def make(name, node_id=None):
    body = {"username": name, "domain": name + ".xcp.test", "package_id": pkg, "password": PW}
    if node_id:
        body["node_id"] = node_id
    st, a = api("POST", "/accounts", body)
    return st, a


st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]

if phase == "add":
    st, r = api("POST", "/server/nodes", {"name": "E2E node", "address": NODEIP, "public_ip": NODEIP})
    check(st == 201 and r["node"]["status"] == "pending" and "PRIVATE KEY" in r["bundle"]["key"], "a node is added with a bundle", f"{st}")
    open("/tmp/node-bundle.json", "w").write(json.dumps(r["bundle"]))
    check(oct(os.stat("/tmp/node-bundle.json").st_mode & 0o777) in ("0o644", "0o600"), "the bundle is a file to copy", "")
    st, r2 = api("POST", "/server/nodes", {"name": "E2E node", "address": "other.example"})
    check(st == 409, "a name twice is refused", f"{st}")
    st, n = api("GET", "/server/nodes")
    check(len(n["items"]) == 1 and "key" not in json.dumps(n), "the list has no key material", "")
    st, r3 = make("early1", n["items"][0]["id"])
    check(st == 409, "an account cannot be placed on a node that has not answered yet", f"{st} {r3}")

elif phase == "account":
    n = node()
    for _ in range(30):  # the node's agent was started a moment ago
        st, n2 = api("POST", f"/server/nodes/{n['id']}/check")
        if n2.get("status") == "online":
            break
        time.sleep(2)
    n = n2
    check(st == 200 and n["status"] == "online" and n["version"] and n["hostname"], "the node answers over mutual TLS", f"{st} {n}")
    st, lc = make("lc1")
    wait_job(lc["job_id"])
    st, a = make("nd1", n["id"])
    check(st == 202 and a["node_id"] == n["id"], "an account is made on the node", f"{st} {a}")
    j = wait_job(a["job_id"])
    check(j["status"] == "succeeded", "its job succeeds", f"{j}")
    st, row = api("GET", f"/accounts/{a['id']}")
    check(row["status"] == "active" and row["node_id"] == n["id"], "and it is active", f"{row}")
    check(sh("id", "nd1").returncode != 0 and not os.path.exists("/home/nd1"), "nothing of it is on this server", "")
    check(sh("id", "lc1").returncode == 0 and os.path.exists("/home/lc1"), "an account made here is here", "")
    st, zones = api("GET", f"/dns/zones?account_id={a['id']}")
    z = zones["items"][0]
    st, zz = api("GET", f"/dns/zones/{z['id']}")
    apex = [r for r in zz["records"] if r["name"] in ("@", "nd1.xcp.test") and r["type"] == "A"]
    check(apex and apex[0]["content"] == NODEIP, "its zone points at the node's address", f"{apex}")
    out = sh("dig", "@127.0.0.1", "+short", "+norecurse", "nd1.xcp.test", "A").stdout.split()
    check(out == [NODEIP], "this server's DNS answers with it", f"{out}")
    # What the node does not do yet is refused, clearly.
    u = Session()
    u.login("nd1", PW)
    # Mail of an account on a node (ADR-0160): the node holds the mailbox, its mail name points to the node, mail sent to the node is delivered
    # there and read over IMAP there; mail apps and webmail are told the node's host name. This server has no mail server at all (--no-mail).
    mail_a = [r for r in zz["records"] if r["name"] in ("mail", "mail.nd1.xcp.test") and r["type"] == "A"]
    check(mail_a and mail_a[0]["content"] == NODEIP, "its mail name points at the node", f"{mail_a}")
    st, o = u.call("GET", f"/accounts/{a['id']}/mail")
    check(st == 200 and o.get("server") == n["hostname"], "mail apps are told the node's host name", f"{st} {o}")
    st, mb = u.call("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "box1", "password": PW})
    check(st == 202, "a mailbox is made", f"{st} {mb}")
    j = u.wait_job(mb.get("job_id", ""))
    check(j.get("status") == "succeeded", "and applied on the node", f"{j}")
    import imaplib, smtplib, ssl
    from email.message import EmailMessage
    msg = EmailMessage()
    msg["From"], msg["To"], msg["Subject"] = "someone@example.org", "box1@nd1.xcp.test", "to the node"
    msg.set_content("Hello node.\n")
    err = None
    for _ in range(20):  # greylisting or a reload may defer the first try
        try:
            with smtplib.SMTP(NODEIP, 25, timeout=30) as c:
                c.send_message(msg)
            err = None
            break
        except (smtplib.SMTPException, OSError) as e:
            err = e
            time.sleep(3)
    check(err is None, "the node's mail server accepts mail for the mailbox", str(err))
    insecure = ssl.create_default_context()
    insecure.check_hostname, insecure.verify_mode = False, ssl.CERT_NONE
    got = None
    for _ in range(40):
        try:
            with imaplib.IMAP4_SSL(NODEIP, 993, ssl_context=insecure, timeout=30) as m:
                m.login("box1@nd1.xcp.test", PW)
                m.select("INBOX")
                _, ids = m.search(None, "SUBJECT", '"to the node"')
                if ids[0].split():
                    got = True
                    break
        except (imaplib.IMAP4.error, OSError) as e:
            got = e
        time.sleep(1)
    check(got is True, "and delivers it, read over IMAP on the node", str(got))
    st, w = u.call("POST", f"/mailboxes/{mb['id']}/webmail")
    check(st == 200 and w["url"].startswith(f"https://{n['hostname']}:2096/webmail/"), "webmail opens on the node's host name", f"{st} {w}")
    # Calendars (ADR-0163): CalDAV at the panel's /cal/ reaches the node's Radicale through its agent, as the mailbox.
    import base64, urllib.error, urllib.request
    import xcpe2e
    creq = urllib.request.Request("https://127.0.0.1:2443/cal/box1@nd1.xcp.test/", method="PROPFIND", data=b"",
                                  headers={"Depth": "0", "Authorization": "Basic " + base64.b64encode(f"box1@nd1.xcp.test:{PW}".encode()).decode()})
    try:
        with urllib.request.urlopen(creq, context=xcpe2e._ctx, timeout=30) as cr:
            cst, cbody = cr.status, cr.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        cst, cbody = e.code, e.read().decode(errors="replace")
    if cst == 403 and "package" in cbody:
        print("SKIP calendars: not in the Default package")
    else:
        check(cst == 207 and "multistatus" in cbody, "CalDAV reaches the node's Radicale as the mailbox", f"{cst} {cbody[:200]}")
    # Mailing lists (ADR-0164): the node runs Mailman (installed with --mailing-lists); the panel manages it through the node's agent, and a post sent
    # to the node is distributed by the node's Mailman to a subscriber there.
    st, ov = u.call("GET", f"/accounts/{a['id']}/lists")
    check(st == 200 and ov.get("available"), "the node's Mailman is there for its account", f"{st} {ov}")
    st, lst = u.call("POST", f"/accounts/{a['id']}/lists", {"name": "news", "domain": "nd1.xcp.test", "owner": "box1@nd1.xcp.test", "description": "on the node"})
    check(st == 201 and lst.get("owners") == ["box1@nd1.xcp.test"], "a list is made in the node's Mailman", f"{st} {lst}")
    st, r = u.call("POST", f"/accounts/{a['id']}/lists/{lst.get('id')}/members", {"email": "box1@nd1.xcp.test"})
    check(st == 204, "a subscriber is added there", f"{st} {r}")
    post = EmailMessage()
    post["From"], post["To"], post["Subject"] = "box1@nd1.xcp.test", "news@nd1.xcp.test", "a post on the node"
    post.set_content("Hello list.\n")
    err = None
    for _ in range(20):  # Postfix reads Mailman's new address after its reload
        try:
            with smtplib.SMTP(NODEIP, 25, timeout=30) as c:
                c.send_message(post)
            err = None
            break
        except (smtplib.SMTPException, OSError) as e:
            err = e
            time.sleep(3)
    check(err is None, "the node accepts mail for the list", str(err))
    got = None
    for _ in range(60):
        try:
            with imaplib.IMAP4_SSL(NODEIP, 993, ssl_context=insecure, timeout=30) as m:
                m.login("box1@nd1.xcp.test", PW)
                m.select("INBOX")
                _, ids = m.search(None, "SUBJECT", '"a post on the node"')
                if ids[0].split():
                    got = True
                    break
        except (imaplib.IMAP4.error, OSError) as e:
            got = e
        time.sleep(1)
    check(got is True, "and its Mailman distributes it to the subscriber", str(got))
    st, r = api("DELETE", f"/server/nodes/{n['id']}")
    check(st == 409 and r.get("code") == "in_use", "a node with an account is not removed", f"{st} {r}")
    st, r = api("POST", f"/accounts/{lc['id']}/rename", {"username": "lc1b"})
    wait_job(r.get("job_id", ""))
    check(sh("id", "lc1b").returncode == 0, "a local account is renamed as before", f"{st}")
    api("POST", f"/accounts/{lc['id']}/rename", {"username": "lc1"})
    wait_job(api("GET", f"/accounts/{lc['id']}")[1].get("job_id", ""))

elif phase == "down":
    # The node is stopped: its account's calls fail, the rest of the panel goes on.
    a = acct("nd1")
    st, r = api("POST", f"/accounts/{a['id']}/suspend", {"reason": "node is down"})
    j = wait_job(r.get("job_id", ""))
    time.sleep(1)
    st, row = api("GET", f"/accounts/{a['id']}")
    check(j["status"] != "succeeded" or row["status"] == "error", "a change to an account on a stopped node does not succeed", f"{j.get('status')} {row['status']}")
    check(sh("id", "nd1").returncode != 0, "and was not done here instead", "")
    t0 = time.time()
    st, b = make("lc2")
    j = wait_job(b["job_id"])
    check(j["status"] == "succeeded" and time.time() - t0 < 60, "an account is still made on this server", f"{j.get('status')}")
    st, r = api("POST", f"/server/nodes/{node()['id']}/check")
    check(r["status"] == "offline" and r["detail"], "the node is seen to be offline, with why", f"{r}")
    st, c = make("late1", node()["id"])
    check(st == 409 and c.get("code") == "node_down", "no account is placed on it meanwhile", f"{st} {c}")

elif phase == "up":
    for _ in range(30):  # the connection to a node that was stopped is made again after a short back-off
        st, r = api("POST", f"/server/nodes/{node()['id']}/check")
        if r.get("status") == "online":
            break
        time.sleep(2)
    check(r["status"] == "online", "the node is back", f"{r}")
    a = acct("nd1")
    st, r = api("POST", f"/accounts/{a['id']}/unsuspend")
    wait_job(r.get("job_id", ""))
    deadline = time.time() + 30
    while time.time() < deadline and api("GET", f"/accounts/{a['id']}")[1]["status"] != "active":
        time.sleep(1)
    check(api("GET", f"/accounts/{a['id']}")[1]["status"] == "active", "the account is active again", "")

elif phase in ("move", "moveback"):
    # Moving an account to the node and back (ADR-0120). lc1 has a file, a database with a row and a backup.
    n = node()
    a = acct("lc1")

    def wait_long(job_id, seconds=240):
        end = time.time() + seconds
        while time.time() < end:
            st, j = api("GET", f"/jobs/{job_id}")
            if j and j["status"] in ("succeeded", "failed"):
                return j
            time.sleep(1)
        return {"status": "timeout"}

    def apex():
        st, zones = api("GET", f"/dns/zones?account_id={a['id']}")
        st, zz = api("GET", f"/dns/zones/{zones['items'][0]['id']}")
        out = []
        for r in zz["records"]:
            if r["name"] in ("@", "lc1.xcp.test") and r["type"] == "A":
                out += r["content"] if isinstance(r["content"], list) else [r["content"]]
        return out

    def apex_is(want, seconds=40):  # the zones are made again by a job of their own, a moment after the move
        end = time.time() + seconds
        while time.time() < end and not want(apex()):
            time.sleep(1)
        return want(apex())

    if phase == "move":
        u = Session()
        u.login("lc1", PW)
        os.makedirs("/home/lc1/public_html", exist_ok=True)
        open("/home/lc1/public_html/index.html", "w").write("moved-file-marker\n")
        sh("chown", "-R", "lc1:", "/home/lc1/public_html")
        sh("chmod", "755", "/home/lc1", "/home/lc1/public_html")
        st, w = u.call("POST", f"/accounts/{a['id']}/database-wizard", {"database": "mv", "user": "app", "password": PW})
        wait_job(w.get("job_id", ""))
        r = sh("mariadb", "-e", "CREATE TABLE lc1_mv.t (v VARCHAR(40)); INSERT INTO lc1_mv.t VALUES ('moved-row-marker')")
        check(r.returncode == 0, "the account has a file and a database row", r.stderr)
        st, b = u.call("POST", f"/accounts/{a['id']}/backups")
        wait_job(b.get("job_id", ""))
        st, lst = u.call("GET", f"/accounts/{a['id']}/backups")
        old = lst["backups"][0]["file"]
        open("/tmp/moved-backup-name", "w").write(old)
        # Refusals first.
        st, r = api("POST", f"/accounts/{a['id']}/node", {"node_id": ""})
        check(st == 409 and r.get("code") == "same_node", "moving an account to where it is is refused", f"{st} {r}")
        st, r = u.call("POST", f"/accounts/{a['id']}/node", {"node_id": n["id"]})
        check(st in (401, 403, 404), "the account's own user cannot move it", f"{st}")
        st, r = api("POST", f"/accounts/{a['id']}/node", {"node_id": "nope"})
        check(st in (400, 404, 409), "a node that is not there is refused", f"{st}")
        st, r = api("POST", f"/accounts/{a['id']}/node", {"node_id": n["id"]})
        check(st == 202, "the move starts", f"{st} {r}")
        j = wait_long(r["job_id"])
        check(j["status"] == "succeeded", "the move's job succeeds", f"{j}")
        row = api("GET", f"/accounts/{a['id']}")[1]
        check(row["node_id"] == n["id"] and row["status"] == "active", "the account is on the node and active", f"{row}")
        check(sh("id", "lc1").returncode != 0 and not os.path.exists("/home/lc1"), "its user and home are gone from this server", "")
        check(sh("mariadb", "-N", "-B", "-e", "SHOW DATABASES LIKE 'lc1_mv'").stdout.strip() == "", "and its database", "")
        check(not os.path.exists("/var/backups/xcp/lc1"), "and its backups here", "")
        check(apex_is(lambda v: v == [NODEIP]), "its DNS points at the node", f"{apex()} want {NODEIP}")
        st, lst = api("GET", f"/accounts/{a['id']}/backups")
        check(any(x["file"] == old for x in lst.get("backups", [])), "its backups are still listed", f"{lst}")
        st, r = api("POST", f"/accounts/{a['id']}/node", {"node_id": n["id"]})
        check(st == 409 and r.get("code") == "same_node", "and moving it there again is refused", f"{st} {r}")
    else:
        st, r = api("POST", f"/accounts/{a['id']}/node", {"node_id": ""})
        check(st == 202, "the move back starts", f"{st} {r}")
        j = wait_long(r["job_id"])
        check(j["status"] == "succeeded", "its job succeeds", f"{j}")
        row = api("GET", f"/accounts/{a['id']}")[1]
        check(not row.get("node_id") and row["status"] == "active", "the account is back on this server", f"{row}")
        check(sh("id", "lc1").returncode == 0 and open("/home/lc1/public_html/index.html").read() == "moved-file-marker\n", "its file came back", "")
        check(sh("mariadb", "-N", "-B", "-e", "SELECT v FROM lc1_mv.t").stdout.strip() == "moved-row-marker", "and its database row", "")
        old = open("/tmp/moved-backup-name").read()
        check(os.path.exists("/var/backups/xcp/lc1/" + old), "and its backup", "")
        check(apex_is(lambda v: v and v != [NODEIP]), "its DNS points here again", f"{apex()}")

elif phase == "finish":
    a = acct("nd1")
    st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "nd1"})
    j = wait_job(t["job_id"])
    check(j["status"] == "succeeded" and acct("nd1") is None, "terminating the account on the node works", f"{j}")
    n = node()
    st, r = api("DELETE", f"/server/nodes/{n['id']}")
    check(st == 204, "then the node is removed", f"{st} {r}")
    for name in ("lc1", "lc2"):
        x = acct(name)
        if x:
            st, t = api("POST", f"/accounts/{x['id']}/terminate", {"confirm": name})
            wait_job(t["job_id"])
finish()
