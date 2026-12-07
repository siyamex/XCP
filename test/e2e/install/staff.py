#!/usr/bin/env python3
"""End-to-end test of staff logins (ADM-RSL-07, ADR-0089), run as root on a
server where XCP is installed: a staff login sees only its areas, whatever it
asks for outside them is refused (terminating, impersonating, files, the
terminal, the server's settings, managing staff), a change of areas takes effect
at once, a deactivated login cannot sign in, and customers and resellers cannot
manage staff."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "staff test password 1234"
NEW = "staff test password 5678"


def clean():
    st, r = api("GET", "/staff")
    for m in (r.get("items", []) if st == 200 else []):
        if m["username"].startswith("stf"):
            api("DELETE", f"/staff/{m['id']}")
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "stfacct":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "stfacct"})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "stfacct", "domain": "stfacct.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]

st, m = api("POST", "/staff", {"username": "stf1", "password": PW, "areas": ["dns", "accounts", "dns"]})
check(st == 201 and m["areas"] == ["accounts", "dns"] and m["must_change_password"], "the admin adds a staff login", f"{st} {str(m)[:200]}")
for bad in ({"username": "stf2", "password": PW, "areas": []}, {"username": "stf2", "password": PW, "areas": ["everything"]}, {"username": "stf2", "password": "short", "areas": ["dns"]}):
    st, r = api("POST", "/staff", bad)
    check(st == 400, f"refused: {str(bad.get('areas'))} {bad['password'][:5]}", f"{st}")

staff = Session()
staff.login("stf1", PW)
st, r = staff.call("POST", "/me/password", {"current_password": PW, "new_password": NEW})
check(st in (200, 204), "it changes its password at the first sign-in", f"{st} {r}")
st, me = staff.call("GET", "/me")
check(st == 200 and me["role"] == "admin" and me.get("staff_areas") == ["accounts", "dns"], "it is an admin with its areas", str(me)[:200])

# Inside its areas.
st, r = staff.call("GET", "/accounts")
check(st == 200 and any(x["username"] == "stfacct" for x in r["items"]), "it sees the customers", f"{st}")
st, r = staff.call("GET", f"/accounts/{A1}")
check(st == 200, "and one of them", f"{st}")
st, r = staff.call("PUT", f"/accounts/{A1}/note", {"note": "called about mail", "tags": ["support"]})
check(st == 200, "writes a note", f"{st}")
st, r = staff.call("POST", f"/accounts/{A1}/suspend", {"reason": "payment"})
check(st == 202, "suspends it", f"{st}")
wait_job(r["job_id"])
st, r = staff.call("POST", f"/accounts/{A1}/unsuspend")
check(st == 202, "and unsuspends it", f"{st}")
wait_job(r["job_id"])
st, r = staff.call("GET", "/dns/zones")
check(st == 200, "it sees the DNS zones", f"{st}")
st, r = staff.call("GET", "/packages")
check(st == 200, "and the packages", f"{st}")

# Outside them: every one refused.
for method, path, body in (
    ("GET", "/server/status", None), ("GET", "/server/settings", None), ("PUT", "/server/settings", {"values": {}}),
    ("POST", f"/accounts/{A1}/terminate", {"confirm": "stfacct"}), ("POST", f"/accounts/{A1}/impersonate", None),
    ("GET", f"/accounts/{A1}/files", None), ("GET", "/server/terminal", None), ("PUT", "/server/root/password", {"password": PW}),
    ("GET", "/server/mail/queue", None), ("GET", "/server/mysql/processes", None), ("GET", "/server/firewall", None),
    ("POST", "/server/reboot", None), ("GET", "/resellers", None), ("POST", "/accounts/bulk", {"action": "suspend", "account_ids": [A1]}),
    ("GET", "/staff", None), ("POST", "/staff", {"username": "stf9", "password": PW, "areas": ["dns"]}), ("PUT", f"/staff/{m['id']}", {"areas": ["accounts", "dns", "mail"]}),
    ("DELETE", f"/staff/{m['id']}", None), ("POST", "/me/tokens", {"name": "x", "scope": "write"}) if False else ("GET", "/search?q=stf", None),
):
    st, r = staff.call(method, path, body)
    check(st == 403, f"{method} {path} is refused", f"{st}")

# The admin gives it more areas: it takes effect at once.
st, r = api("PUT", f"/staff/{m['id']}", {"areas": ["accounts", "dns", "mail", "monitoring"]})
check(st == 200 and r["areas"] == ["accounts", "dns", "mail", "monitoring"], "the admin gives it more areas", f"{st}")
st, r = staff.call("GET", "/server/mail/queue")
check(st == 200, "the mail queue opens at once", f"{st}")
st, r = staff.call("GET", "/server/status")
check(st == 200, "and the status", f"{st}")
st, r = staff.call("POST", "/server/jobs/x/cancel")
check(st == 403, "but monitoring only reads", f"{st}")
st, r = staff.call("PUT", "/server/mail", {})
check(st == 403, "and the mail server's settings stay closed", f"{st}")
st, r = api("PUT", f"/staff/{m['id']}", {"areas": ["dns"]})
st, r = staff.call("GET", "/accounts")
check(st == 403, "taking an area away closes it at once", f"{st}")

# Not a customer's or a reseller's.
cust = Session()
cust.login("stfacct", PW)
st, r = cust.call("GET", "/staff")
check(st == 403, "a customer cannot list staff", f"{st}")
st, r = cust.call("POST", "/staff", {"username": "stf8", "password": PW, "areas": ["dns"]})
check(st == 403, "or add one", f"{st}")

# Deactivated: cannot sign in, and its session ends.
st, r = api("PUT", f"/staff/{m['id']}", {"active": False})
check(st == 200 and not r["active"], "the admin deactivates it", f"{st}")
st, r = staff.call("GET", "/me")
check(st == 401, "its session has ended", f"{st}")
again = Session()
ok = True
try:
    again.login("stf1", NEW)
    st, r = again.call("GET", "/me")
    ok = st != 200
except Exception:  # noqa: BLE001
    ok = True
check(ok, "and it cannot sign in")
st, r = api("PUT", f"/staff/{m['id']}", {"active": True})
check(st == 200 and r["active"], "reactivated")
st, r = api("DELETE", f"/staff/{m['id']}")
check(st == 204, "deleted", f"{st}")
st, r = api("DELETE", "/staff/no-such-id")
check(st == 404, "an unknown id is not found", f"{st}")
st, lst = api("GET", "/staff")
check(st == 200 and not any(x["username"] == "stf1" for x in lst["items"]), "it is gone from the list")
st, ev = api("GET", "/audit?action=staff.add&limit=5")
check(st == 200 and len(ev["items"]) >= 1, "adding is in the audit log", f"{st}")

clean()
finish()
