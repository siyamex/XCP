#!/usr/bin/env python3
"""End-to-end test of support tickets (ADM-SUP-01, RSL-SUP-01, USR-SUP-01, ADR-0106), run as root on a
server where XCP and Postfix are installed (outgoing mail is held back so it can be read). A customer of a
reseller writes to the reseller, the reseller answers (the customer is mailed), leaves a note the customer
never sees, and hands the ticket to the admin, who answers; a customer of the admin writes to the admin; a
reseller writes to the admin; other customers and resellers see none of it; sub-users have no access; input
is checked and the number of open tickets is bounded."""
import email, sqlite3, subprocess, time
from email.header import decode_header, make_header

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "tickets test password 1234"
CUST_MAIL = "tkcust@remote.invalid"


def sh(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True)


def queued_to(addr, contains, secs=40):
    """The text of a deferred message to addr whose subject or body has contains."""
    end = time.time() + secs
    while time.time() < end:
        st, q = api("GET", "/server/mail/queue")
        for m in (q["items"] if st == 200 else []):
            if m["queue"] != "deferred" or not any(r["address"] == addr for r in m["recipients"]):
                continue
            raw = sh("postcat", "-q", m["id"]).stdout.split("*** HEADER EXTRACTED")[0]
            msg = email.message_from_string(raw[raw.find("Received:") if "Received:" in raw else 0:])
            text = str(make_header(decode_header(msg.get("Subject", "")))) + "\n" + (msg.get_payload(decode=True) or b"").decode("utf-8", "replace")
            if contains in text:
                return text
        time.sleep(2)
    return ""


def clean_tickets():
    """Tickets of resellers and of removed accounts outlive a run: forget the ones of these names."""
    try:
        db = sqlite3.connect("/var/lib/xcp/xcp.db", timeout=10)
        db.execute("DELETE FROM tickets WHERE opener_name IN ('tkres1', 'tkres2', 'tkc1', 'tkc2', 'tkc3')")
        db.commit()
        db.close()
    except sqlite3.Error as e:
        print("could not clean tickets:", e)


def clean():
    clean_tickets()
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] in ("tkc1", "tkc2", "tkc3"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    sh("postsuper", "-d", "ALL", "deferred")


st, rs = api("GET", "/resellers")
have = {r["username"]: r for r in rs["items"]}
for name in ("tkres1", "tkres2"):
    if name not in have:
        limits = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": f"{name}@remote.invalid", "limits": limits})
        check(st == 201, f"reseller {name} created", f"{st} {str(r)[:200]}")
res1, res2 = Session(), Session()
res1.login("tkres1", PW)
res2.login("tkres2", PW)
clean()
sh("postconf", "-e", "defer_transports = smtp")
sh("postfix", "reload")
try:
    st, fl = api("GET", "/feature-lists")
    flist = fl["items"][0]["id"]
    st, pk = res1.call("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "TK plan":
            res1.call("DELETE", f"/packages/{p['id']}")
    st, pkg = res1.call("POST", "/packages", {"name": "TK plan", "feature_list_id": flist, "limits": {"disk_mb": 2048, "bandwidth_mb": 10240, "shell": "none"}})
    st, a1 = res1.call("POST", "/accounts", {"username": "tkc1", "domain": "tkc1.xcp.test", "package_id": pkg["id"], "password": PW, "email": CUST_MAIL})
    check(st in (200, 201, 202), "the reseller makes a customer", f"{st} {a1}")
    wait_job(a1["job_id"])
    st, pd = api("GET", "/packages")
    default = next(p for p in pd["items"] if p["name"] == "Default")["id"]
    st, a2 = api("POST", "/accounts", {"username": "tkc2", "domain": "tkc2.xcp.test", "package_id": default, "password": PW})
    wait_job(a2["job_id"])
    st, a3 = res2.call("GET", "/packages")
    cust1, cust2 = Session(), Session()
    cust1.login("tkc1", PW)
    cust2.login("tkc2", PW)
    sh("postsuper", "-d", "ALL", "deferred")

    # A customer of a reseller writes to the reseller.
    st, r = cust1.call("POST", "/tickets", {"subject": "ab", "body": "x"})
    check(st == 400, "a subject that is too short is refused", f"{st}")
    st, r = cust1.call("POST", "/tickets", {"subject": "My site is slow", "body": "Pages take ten seconds.\nSince Monday."})
    check(st == 201 and r["ticket"]["handler"] == "reseller" and r["ticket"]["status"] == "open" and len(r["messages"]) == 1, "a customer opens a ticket to its reseller", f"{st} {r}")
    tid = r["ticket"]["id"]
    st, l = res1.call("GET", "/tickets")
    check(st == 200 and l["waiting"] == 1 and l["items"][0]["id"] == tid and l["items"][0]["waiting"], "it waits in the reseller's inbox", f"{st} {l}")
    check(queued_to("tkres1@remote.invalid", "My site is slow") != "", "and the reseller is mailed")
    st, l = api("GET", "/tickets")
    check(st == 200 and all(x["id"] != tid for x in l["items"]), "the admin's inbox does not have it")
    st, l = api("GET", "/tickets?scope=all")
    check(any(x["id"] == tid for x in l["items"]), "but the admin sees every ticket on request")
    for who, s in (("another customer", cust2), ("another reseller", res2)):
        st, r = s.call("GET", f"/tickets/{tid}")
        check(st == 404, f"{who} does not see it", f"{st}")
    st, r = cust2.call("POST", f"/tickets/{tid}/messages", {"body": "me too"})
    check(st == 404, "nor write in it", f"{st}")
    st, l = cust2.call("GET", "/tickets")
    check(st == 200 and l["items"] == [], "its own list is empty")

    # The reseller answers; the customer is mailed.
    sh("postsuper", "-d", "ALL", "deferred")
    st, r = res1.call("POST", f"/tickets/{tid}/messages", {"body": "Try clearing the cache plugin, please."})
    check(st == 201 and r["ticket"]["status"] == "answered" and r["can_note"], "the reseller answers", f"{st} {r}")
    text = queued_to(CUST_MAIL, "Reply to your ticket: My site is slow")
    check("Try clearing the cache plugin" in text and "tkres1" not in text, "the customer is mailed the answer", repr(text[-300:]))
    st, l = cust1.call("GET", "/tickets")
    check(l["waiting"] == 1 and l["items"][0]["status"] == "answered", "and it waits for the customer", str(l))
    # A note.
    st, r = res1.call("POST", f"/tickets/{tid}/messages", {"body": "Probably the PHP memory limit.", "note": True})
    check(st == 201 and r["messages"][-1]["note"] and r["ticket"]["status"] == "answered", "the reseller leaves a note", f"{st}")
    st, r = cust1.call("GET", f"/tickets/{tid}")
    check(st == 200 and len(r["messages"]) == 2 and "PHP memory" not in str(r) and not r["can_note"] and not r["can_escalate"], "the customer does not see the note", str(r)[:300])
    st, r = cust1.call("POST", f"/tickets/{tid}/messages", {"body": "A note of mine", "note": True})
    check(st == 400, "and cannot leave one", f"{st}")
    st, r = cust1.call("POST", f"/tickets/{tid}/messages", {"body": "Cleared it, still slow."})
    check(st == 201 and r["ticket"]["status"] == "open", "the customer answers and the ticket is open again", f"{st}")

    # Escalation.
    st, r = cust1.call("POST", f"/tickets/{tid}/escalate", {})
    check(st == 409 and r.get("code") == "not_escalatable", "a customer cannot escalate", f"{st} {r}")
    st, r = res2.call("POST", f"/tickets/{tid}/escalate", {})
    check(st == 404, "nor another reseller", f"{st}")
    sh("postsuper", "-d", "ALL", "deferred")
    st, r = res1.call("POST", f"/tickets/{tid}/escalate", {"why": "Looks like a server problem."})
    check(st == 200 and r["handler"] == "admin" and r["escalated"] and r["status"] == "open", "the reseller hands it to the admin", f"{st} {r}")
    st, l = res1.call("GET", "/tickets")
    check(l["items"] == [], "it left the reseller's inbox", str(l))
    st, r = api("GET", f"/tickets/{tid}")
    check(st == 200 and len(r["messages"]) == 5 and r["messages"][-1]["note"] and "server problem" in r["messages"][-1]["body"], "the admin has it with the note", str(r)[:400])
    st, l = api("GET", "/tickets")
    check(any(x["id"] == tid and x["waiting"] and x["escalated"] for x in l["items"]), "waiting in the admin's inbox")
    st, r = cust1.call("GET", f"/tickets/{tid}")
    check(r["ticket"]["handler"] == "admin" and len(r["messages"]) == 3, "the customer sees that the admin has it, and no note")
    sh("postsuper", "-d", "ALL", "deferred")
    st, r = api("POST", f"/tickets/{tid}/messages", {"body": "Found it: a full disk. Fixed."})
    check(st == 201 and r["ticket"]["status"] == "answered" and r["messages"][-1]["role"] == "admin", "the admin answers", f"{st}")
    text = queued_to(CUST_MAIL, "Reply to your ticket: My site is slow")
    check("a full disk" in text, "the customer is mailed", repr(text[-200:]))
    st, r = cust1.call("POST", f"/tickets/{tid}/close")
    check(st == 200 and r["ticket"]["status"] == "closed", "the customer closes it", f"{st}")
    st, l = cust1.call("GET", "/tickets?status=closed")
    check(len(l["items"]) == 1, "it is in the closed list")
    st, l = cust1.call("GET", "/tickets?status=nonsense")
    check(st == 400, "a bad state is refused", f"{st}")
    st, r = cust1.call("POST", f"/tickets/{tid}/messages", {"body": "It is slow again."})
    check(st == 201 and r["ticket"]["status"] == "open", "writing in a closed ticket opens it again", f"{st}")

    # A customer of the admin, and a reseller, write to the admin.
    st, r = cust2.call("POST", "/tickets", {"subject": "Invoice question", "body": "Where is my invoice?"})
    check(st == 201 and r["ticket"]["handler"] == "admin", "a customer of the admin writes to the admin", f"{st} {r}")
    t2 = r["ticket"]["id"]
    st, r = res2.call("POST", "/tickets", {"subject": "Reseller question", "body": "How do I add an IP?"})
    check(st == 201 and r["ticket"]["handler"] == "admin" and not r["can_escalate"], "a reseller writes to the admin", f"{st} {r}")
    t3 = r["ticket"]["id"]
    st, l = api("GET", "/tickets")
    check({t2, t3} <= {x["id"] for x in l["items"]}, "both wait in the admin's inbox")
    st, r = res1.call("GET", f"/tickets/{t3}")
    check(st == 404, "another reseller does not see the reseller's ticket", f"{st}")
    st, r = api("POST", "/tickets", {"subject": "From the admin", "body": "x"})
    check(st == 403, "the admin does not open tickets", f"{st}")
    st, r = api("POST", f"/tickets/{t3}/messages", {"body": "Use the IPs page."})
    check(st == 201 and r["ticket"]["status"] == "answered", "the admin answers the reseller", f"{st}")
    st, l = res2.call("GET", "/tickets")
    check(l["waiting"] == 1 and l["items"][0]["mine"], "the reseller sees the answer in its own tickets")

    # Sub-users and limits.
    st, tm = cust1.call("POST", f"/accounts/{a1['id']}/team", {"name": "helper", "password": PW, "permissions": ["email"]})
    if st in (200, 201):
        sub = Session()
        sub.login("tkc1.helper", PW)
        sub.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
        st, r = sub.call("GET", "/tickets")
        check(st == 403, "a sub-user has no tickets", f"{st}")
    else:
        check(False, "a sub-user for the access check", f"{st} {tm}")
    made = 0
    for i in range(12):
        st, r = cust2.call("POST", "/tickets", {"subject": f"filler number {i}", "body": "x"})
        made += st == 201
        if st == 409:
            check(r.get("code") == "limit_reached", "the limit says so", str(r))
            break
    check(made == 9, "ten open tickets at most", f"{made} made after one was open")
finally:
    sh("postconf", "-X", "defer_transports")
    sh("postfix", "reload")
    sh("postsuper", "-d", "ALL", "deferred")
    clean()
finish()
