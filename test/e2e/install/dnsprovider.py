#!/usr/bin/env python3
"""End-to-end test of external DNS providers (ADM-DNS-08, ADR-0107), run as root on a server where XCP
is installed. No real Cloudflare token is used: a dummy token is kept sealed and never returned, tested
into a known state (the provider refuses it, or cannot be reached), refused when malformed, kept out of
the audit log, and only the admin may use any of it. A zone can be assigned, its failed push (the
dummy token is refused) is reported with the reason, it can be taken off, and a provider that a zone
uses cannot be removed. Pushing real records is covered by the unit tests against a fake provider."""
import sqlite3, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "dns provider test password 1234"
TOKEN = "e2e-dummy-cloudflare-token-ABC123"
STATES = {"unreachable", "bad_token", "rate_limited", "failed"}


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] == "dpz1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "dpz1"})
            wait_job(t["job_id"])
    st, l = api("GET", "/server/dns-providers")
    for p in l.get("items", []) if st == 200 else []:
        if p["name"].startswith("E2E "):
            api("DELETE", f"/server/dns-providers/{p['id']}")


clean()
try:
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, a = api("POST", "/accounts", {"username": "dpz1", "domain": "dpz1.xcp.test", "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    end = time.time() + 30
    zone = None
    while time.time() < end and not zone:
        st, zs = api("GET", f"/dns/zones?account_id={a['id']}")
        zone = next((z for z in zs.get("items", []) if z["name"] == "dpz1.xcp.test"), None)
        time.sleep(1)
    check(zone is not None, "the account has a zone", str(zs)[:200])

    for body, what in (({"name": "E2E x", "kind": "cloudflare"}, "no token"), ({"name": "", "kind": "cloudflare", "api_token": TOKEN}, "no name"),
                       ({"name": "E2E x", "kind": "route53", "api_token": TOKEN}, "an unknown kind"), ({"name": "E2E x", "kind": "cloudflare", "api_token": "a b"}, "a token with a space")):
        st, r = api("POST", "/server/dns-providers", body)
        check(st == 400, f"{what} is refused", f"{st} {r}")
    st, p = api("POST", "/server/dns-providers", {"name": "E2E Cloudflare", "kind": "cloudflare", "api_token": TOKEN, "account_id": ""})
    check(st == 201 and p["zones"] == 0 and TOKEN not in str(p), "a provider is saved, without its token in the answer", f"{st} {p}")
    pid = p["id"]
    st, r = api("POST", "/server/dns-providers", {"name": "E2E Cloudflare", "kind": "cloudflare", "api_token": TOKEN})
    check(st == 409 and r.get("code") == "name_taken", "the same name twice is refused", f"{st} {r}")
    st, l = api("GET", "/server/dns-providers")
    check(st == 200 and "cloudflare" in l["kinds"] and TOKEN not in str(l), "the list never carries the token", f"{st}")

    # Sealed at rest and not in the audit log.
    db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
    raw = db.execute("SELECT token_sealed FROM dns_providers WHERE id = ?", (pid,)).fetchone()[0]
    aud = " ".join(str(x[0]) for x in db.execute("SELECT details FROM audit_events WHERE action LIKE 'dns_provider.%'"))
    db.close()
    check(isinstance(raw, bytes) and len(raw) > 0 and TOKEN.encode() not in raw, "the token is not stored in the clear")
    check(TOKEN not in aud and aud != "", "nor in the audit log, which has the change")

    st, t = api("POST", f"/server/dns-providers/{pid}/test", {})
    check(st == 200 and t["ok"] is False and t["state"] in STATES and t["detail"], "a dummy token is tested into a known state", f"{st} {t}")
    st, t = api("POST", "/server/dns-providers/nope/test", {})
    check(st == 404, "an unknown provider is not found", f"{st}")

    # A zone at the provider.
    st, r = api("PUT", f"/server/dns-zone-provider/{zone['id']}", {"provider_id": "nope"})
    check(st == 400, "an unknown provider cannot be assigned", f"{st}")
    st, s = api("GET", f"/server/dns-zone-provider/{zone['id']}")
    check(st == 200 and s["assigned"] is False and s["name_servers"] == [], "the zone is on this server only at first", f"{st} {s}")
    st, s = api("PUT", f"/server/dns-zone-provider/{zone['id']}", {"provider_id": pid})
    check(st == 200 and s["assigned"] and s["provider"] == "E2E Cloudflare" and s["job_id"], "the zone is assigned and a push queued", f"{st} {s}")
    end = time.time() + 60
    s = {}
    while time.time() < end:
        st, s = api("GET", f"/server/dns-zone-provider/{zone['id']}")
        if s.get("last_error"):
            break
        time.sleep(2)
    check(bool(s.get("last_error")) and TOKEN not in str(s), "the failed push is reported with a reason, never the token", str(s)[:300])
    st, l = api("GET", "/server/dns-providers")
    check(next(x for x in l["items"] if x["id"] == pid)["zones"] == 1, "the provider counts its zone")
    st, r = api("DELETE", f"/server/dns-providers/{pid}")
    check(st == 409 and r.get("code") == "in_use", "a provider in use cannot be removed", f"{st} {r}")
    st, s = api("POST", f"/server/dns-zone-provider/{zone['id']}/sync")
    check(st == 202 and s["assigned"], "a push can be asked for", f"{st} {s}")

    # Customers have none of it.
    cust = Session()
    cust.login("dpz1", PW)
    for method, path, body in (("GET", "/server/dns-providers", None), ("POST", "/server/dns-providers", {"name": "x", "kind": "cloudflare", "api_token": "y"}),
                               ("GET", f"/server/dns-zone-provider/{zone['id']}", None), ("PUT", f"/server/dns-zone-provider/{zone['id']}", {"provider_id": pid}),
                               ("DELETE", f"/server/dns-zone-provider/{zone['id']}", None), ("POST", f"/server/dns-providers/{pid}/test", {})):
        st, r = cust.call(method, path, body)
        check(st == 403, f"a customer cannot {method} {path}", f"{st}")

    st, r = api("DELETE", f"/server/dns-zone-provider/{zone['id']}?cleanup=false")
    check(st == 204, "the zone is taken off", f"{st}")
    st, s = api("GET", f"/server/dns-zone-provider/{zone['id']}")
    check(s["assigned"] is False, "and is on this server only again")
    st, r = api("DELETE", f"/server/dns-providers/{pid}")
    check(st == 204, "the provider is removed", f"{st}")
finally:
    clean()
finish()
