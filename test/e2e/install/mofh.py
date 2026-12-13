#!/usr/bin/env python3
"""End-to-end test of the MyOwnFreeHost connection (ADR-0104), run as root on a server
where XCP is installed. No real login is used: the panel keeps a dummy login sealed and
never returns it, a customer cannot use any of it, a wrong login is told apart from an
unreachable host (the answer is one of the known states), bad input is refused before it
leaves the server, and the account calls say plainly that no login works yet. The calls
that change things at the host are covered by the unit tests, against a fake host."""
import sqlite3

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api = admin_session.call
PW = "mofh test password 1234"
USER, PASS = "e2e-dummy-api-user", "e2e-dummy-api-password-XYZ"
STATES = {"unreachable", "tls", "ip_not_allowed", "bad_credentials", "failed"}

api("DELETE", "/mofh")
st, r = api("GET", "/mofh")
check(st == 200 and r["configured"] is False, "nothing is saved at first", f"{st} {r}")
st, r = api("POST", "/mofh/accounts", {"username": "e2euser", "password": "pw secret 12345", "email": "o@example.net", "domain": "e2e.example.com", "plan": "p"})
check(st == 409 and r.get("code") == "not_connected", "an account call says that no login is saved", f"{st} {r}")

st, r = api("PUT", "/mofh", {"api_user": "", "api_password": "x"})
check(st == 400, "a login without a user is refused", f"{st} {r}")
st, r = api("PUT", "/mofh", {"api_user": "has space", "api_password": "x"})
check(st == 400, "a user with a space is refused", f"{st}")
st, r = api("PUT", "/mofh", {"api_user": USER})
check(st == 400, "the first save needs a password", f"{st}")

st, r = api("PUT", "/mofh", {"api_user": USER, "api_password": PASS, "insecure_tls": False})
check(st == 200 and r["configured"] and r["user_hint"] == USER[:4] + "…", "a login is saved", f"{st} {r}")
check(PASS not in str(r) and USER not in str(r), "and the answer does not carry it")
st, r = api("GET", "/mofh")
check(st == 200 and r["configured"] and PASS not in str(r) and USER not in str(r), "reading it back shows only the start of the user", f"{st} {r}")

# Sealed at rest, and not in the audit log.
import glob, os
dbs = [p for p in ("/var/lib/xcp/xcp.db", "/var/lib/xcp/panel.db") if os.path.exists(p)] or glob.glob("/var/lib/xcp/*.db")
raw = ""
for path in dbs:
    try:
        c = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
        raw += " ".join(str(x[0]) for x in c.execute("SELECT value FROM settings WHERE key = 'mofh.connection'"))
        aud = " ".join(str(x[0]) for x in c.execute("SELECT details FROM audit_events WHERE action LIKE 'mofh.%'"))
        c.close()
    except sqlite3.Error:
        pass
check(bool(raw) and PASS not in raw, "the password is not stored in the clear", raw[:120])
check(PASS not in aud and USER not in aud, "nor is it in the audit log")

# The test: no real login, so the host refuses or is out of reach; one of the known states, never a crash.
st, t = api("POST", "/mofh/test", {})
check(st == 200 and t["ok"] is False and t["state"] in STATES and t["detail"] and t["packages"] == [], "the saved dummy login is tested and told apart", f"{st} {t}")
st, t2 = api("POST", "/mofh/test", {"api_user": "other-user", "api_password": "other-password"})
check(st == 200 and t2["state"] in STATES, "a login typed in is tested without being saved", f"{st} {t2}")
st, r = api("GET", "/mofh")
check(r["user_hint"] == USER[:4] + "…", "and the saved one is unchanged")
st, t3 = api("POST", "/mofh/test", {"api_user": "x y", "api_password": "z"})
check(st == 400, "a login with a space is refused before it is sent", f"{st}")

# What needs the host answers with a state of the connection, not an error of the panel.
st, r = api("GET", "/mofh/packages")
check(st in (200, 409) and (st == 200 or r.get("code", "").startswith("mofh_")), "the plan list fails plainly or works", f"{st} {r}")
for body, what in (({"username": "ab", "password": "pw secret 12345", "email": "o@example.net", "domain": "e2e.example.com", "plan": "p"}, "a short username"),
                   ({"username": "e2euser", "password": "short", "email": "o@example.net", "domain": "e2e.example.com", "plan": "p"}, "a short password"),
                   ({"username": "e2euser", "password": "pw secret 12345", "email": "nope", "domain": "e2e.example.com", "plan": "p"}, "a bad email"),
                   ({"username": "e2euser", "password": "pw secret 12345", "email": "o@example.net", "domain": "not a domain", "plan": "p"}, "a bad domain")):
    st, r = api("POST", "/mofh/accounts", body)
    check(st == 400, f"{what} is refused", f"{st} {r}")
st, r = api("GET", "/mofh/accounts")
check(st == 200 and r["items"] == [], "no account is recorded", f"{st} {r}")
st, r = api("POST", "/mofh/accounts/nope/suspend", {"reason": "x"})
check(st == 404, "an unknown account is not found", f"{st}")

# Customers have none of it.
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, ex = api("GET", "/accounts?limit=500")
for a in ex["items"]:
    if a["username"] == "mof1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mof1"})
        admin_session.wait_job(t["job_id"])
st, a = api("POST", "/accounts", {"username": "mof1", "domain": "mof1.xcp.test", "package_id": pkg, "password": PW})
admin_session.wait_job(a["job_id"])
cust = Session()
cust.login("mof1", PW)
for method, path, body in (("GET", "/mofh", None), ("PUT", "/mofh", {"api_user": "a", "api_password": "b"}), ("DELETE", "/mofh", None), ("POST", "/mofh/test", {}),
                           ("GET", "/mofh/packages", None), ("GET", "/mofh/accounts", None), ("POST", "/mofh/domain-check", {"domain": "x.example.com"})):
    st, r = cust.call(method, path, body)
    check(st == 403, f"a customer cannot {method} {path}", f"{st}")
api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mof1"})

# Forgetting.
st, r = api("DELETE", "/mofh")
check(st == 204, "the login is forgotten", f"{st}")
st, r = api("GET", "/mofh")
check(r["configured"] is False, "and nothing is saved again")
finish()
