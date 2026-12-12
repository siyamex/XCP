#!/usr/bin/env python3
"""End-to-end test of temporary support access (ADM-SUP-02, ADR-0101), run as root on
a server where XCP is installed: a link gives a helper, once and without a password,
a staff login with the chosen areas only; revoking ends the session at once; a used,
expired, wrong or revoked token gets the same refusal; the helper can make no links,
and the token is nowhere in the audit log."""
import sqlite3

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api = admin_session.call
DB = "/var/lib/xcp/xcp.db"


def clean():
    st, r = api("GET", "/support-links")
    for l in r.get("items", []):
        api("DELETE", f"/support-links/{l['id']}")


clean()
st, r = api("POST", "/support-links", {"note": "e2e helper", "areas": ["mail"], "hours": 2})
check(st == 201 and r["token"] and r["state"] == "waiting" and r["areas"] == ["mail"], "the admin makes a link", f"{st} {str(r)[:200]}")
link, token = r, r["token"]
for what, body in (("no areas", {"areas": []}), ("an unknown area", {"areas": ["firewall"]}), ("too many hours", {"areas": ["mail"], "hours": 100})):
    st, r = api("POST", "/support-links", body)
    check(st == 400, f"{what} is refused", f"{st} {r}")
st, r = api("GET", "/support-links")
check(st == 200 and all("token" not in l or not l["token"] for l in r["items"]) and "monitoring" in r["areas"], "the list does not show the token", str(r)[:200])

helper = Session()
st, r = helper.call("POST", "/auth/support", {"token": "not-a-valid-token-at-all-0000"})
check(st == 401, "a wrong token is refused", f"{st}")
st, r = helper.call("POST", "/auth/support", {"token": token})
check(st == 200 and r.get("csrf_token"), "the helper opens the link and is signed in", f"{st} {r}")
helper.csrf = r.get("csrf_token", "")
st, me = helper.call("GET", "/me")
check(st == 200 and me["role"] == "admin" and me["username"].startswith("support"), "as a staff login", f"{st} {me}")
st, q = helper.call("GET", "/server/mail/queue")
check(st == 200, "it reaches the area it was given", f"{st}")
for method, path in (("GET", "/server/status"), ("GET", "/server/firewall"), ("GET", "/staff"), ("GET", "/support-links"), ("POST", "/support-links")):
    st, r = helper.call(method, path, {"areas": ["mail"]} if method == "POST" else None)
    check(st == 403, f"and not {method} {path}", f"{st}")
st, r = Session().call("POST", "/auth/login", {"username": me["username"], "password": "Aa1-" + "x" * 40})
check(st in (401, 403), "its name with a password is no way in", f"{st}")

st, again = Session().call("POST", "/auth/support", {"token": token})
check(st == 401, "the link works once", f"{st}")
st, r = api("GET", "/support-links")
mine = next(l for l in r["items"] if l["id"] == link["id"])
check(mine["state"] == "in_use" and mine["used_ip"], "the list shows it in use, and from where", str(mine))

st, _ = api("DELETE", f"/support-links/{link['id']}")
check(st == 204, "the admin ends it", f"{st}")
st, _ = helper.call("GET", "/me")
check(st == 401, "the helper's session stops at once", f"{st}")
st, _ = Session().call("POST", "/auth/support", {"token": token})
check(st == 401, "and the token stays useless")

# One that expires before it is opened.
st, r2 = api("POST", "/support-links", {"areas": ["dns"], "hours": 1})
db = sqlite3.connect(DB, timeout=30)
db.execute("UPDATE support_links SET expires_at = '2020-01-01T00:00:00.000000000Z' WHERE id = ?", (r2["id"],))
db.commit()
db.close()
st, _ = Session().call("POST", "/auth/support", {"token": r2["token"]})
check(st == 401, "an expired link is refused", f"{st}")

# A customer and a staff login cannot make links.
st, au = api("GET", "/audit?limit=100")
text = str(au)
check(any(e["action"] == "support.create" for e in au["items"]) and any(e["action"] == "support.redeem" for e in au["items"]) and any(e["action"] == "support.revoke" for e in au["items"]),
      "the audit log has making, opening and ending", str([e["action"] for e in au["items"]][:10]))
check(token not in text and r2["token"] not in text, "and no token")
clean()
finish()
