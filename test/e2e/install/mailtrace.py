#!/usr/bin/env python3
"""End-to-end test of the mail troubleshooter (ADM-MAIL-09, ADR-0085), run as
root on a server where XCP is installed: a mailbox, a forwarder (to a mailbox
and to another server), a forwarder that refuses, a default address, a loop and
an unknown address are each traced to the right outcome with the steps that
explain it; another domain is external; the real MX check is in the trace; bad
input is refused and customers cannot use it."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mail trace test password 1234"
DOMAIN = "mt2.xcp.test"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "mt2":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mt2"})
            wait_job(t["job_id"])


def trace(addr):
    st, r = api("GET", "/server/mail/trace?address=" + addr)
    return st, r


def has(r, kind, status=None):
    return any(s["kind"] == kind and (status is None or s["status"] == status) for s in r["steps"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "mt2", "domain": DOMAIN, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
owner = Session()
owner.login("mt2", PW)
st, o = owner.call("GET", f"/accounts/{acct}/mail")
dom = o["domains"][0]["id"]


def create(path, body):
    st, r = owner.call("POST", path, body)
    check(st == 202, f"create {body.get('local')}", f"{st} {str(r)[:100]}")
    owner.wait_job(r.get("job_id", ""))


create(f"/accounts/{acct}/mailboxes", {"domain_id": dom, "local": "info", "password": PW})
create(f"/accounts/{acct}/forwarders", {"domain_id": dom, "local": "sales", "to": [f"info@{DOMAIN}", "partner@elsewhere.example"]})
create(f"/accounts/{acct}/forwarders", {"domain_id": dom, "local": "old", "fail": "This address is no longer used"})
create(f"/accounts/{acct}/forwarders", {"domain_id": dom, "local": "ping", "to": [f"pong@{DOMAIN}"]})
create(f"/accounts/{acct}/forwarders", {"domain_id": dom, "local": "pong", "to": [f"ping@{DOMAIN}"]})

st, r = trace(f"INFO@{DOMAIN.upper()}")
check(st == 200 and r["outcome"] == "delivered" and r["address"] == f"info@{DOMAIN}" and has(r, "mailbox", "ok") and has(r, "dns"), "a mailbox is delivered to, with the MX check", f"{st} {str(r)[:300]}")
dns = next(s for s in r["steps"] if s["kind"] == "dns")
check(dns["status"] in ("ok", "error") and "MX of" in dns["detail"], "the DNS step reports the MX", str(dns))
st, r = trace(f"sales@{DOMAIN}")
check(st == 200 and r["outcome"] == "forwarded" and has(r, "forwarder", "ok") and has(r, "mailbox", "ok") and has(r, "domain", "info"), "a forwarder is followed to a mailbox and to another server", f"{st} {str(r)[:300]}")
check(any(s["depth"] == 1 for s in r["steps"]), "the forwarded steps are one level deeper")
st, r = trace(f"old@{DOMAIN}")
check(st == 200 and r["outcome"] == "rejected" and has(r, "forwarder", "error") and "no longer used" in str(r["steps"]), "a refusing forwarder says why", f"{st} {str(r)[:200]}")
st, r = trace(f"ping@{DOMAIN}")
check(st == 200 and r["outcome"] == "rejected" and has(r, "result", "error") and "loop" in str(r["steps"]), "a loop is found", f"{st} {str(r)[:200]}")
st, r = trace(f"nobody@{DOMAIN}")
check(st == 200 and r["outcome"] == "rejected" and "unknown user" in str(r["steps"]), "an unknown address is refused", f"{st} {str(r)[:200]}")
st, r = owner.call("PUT", f"/domains/{dom}/mail/catch-all", {"to": [f"info@{DOMAIN}"]})
owner.wait_job(r["job_id"])
st, r = trace(f"whoever@{DOMAIN}")
check(st == 200 and r["outcome"] == "forwarded" and has(r, "catch_all"), "with a default address unknown names go there", f"{st} {str(r)[:200]}")
st, r = trace("someone@not-ours.example")
check(st == 200 and r["outcome"] == "external", "another domain is external", f"{st} {str(r)[:200]}")

for bad in ("", "nobody", "@x.example", "a%20b@x.example"):
    st, r = trace(bad)
    check(st == 400, f"{bad!r} is refused", f"{st}")
st, r = owner.call("GET", f"/server/mail/trace?address=info@{DOMAIN}")
check(st == 403, "a customer cannot use it", f"{st}")

clean()
finish()
