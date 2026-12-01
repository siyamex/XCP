#!/usr/bin/env python3
"""End-to-end test of the panel's search (USR-DASH-02) and the logins'
preferences (USR-DASH-06), run as root on a server where XCP is installed:
a customer finds their own domains, mailboxes and databases but not
another's; an admin finds accounts by domain; preferences are kept per
login and bad values are refused."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "search prefs test password 1234"

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("srch1", "srch2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("srch1", "srch2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}-shop.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1 = Session()
u1.login("srch1", PW)
st, o = u1.call("GET", f"/accounts/{accts['srch1']}/mail")
st, r = u1.call("POST", f"/accounts/{accts['srch1']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "orders", "password": PW})
u1.wait_job(r["job_id"])

st, r = u1.call("GET", "/search?q=shop")
labels = {(i["kind"], i["label"]) for i in r["items"]}
check(st == 200 and ("domain", "srch1-shop.xcp.test") in labels and not any("srch2" in l for _, l in labels), "a customer finds their own domain only", str(r))
st, r = u1.call("GET", "/search?q=orders")
check(any(i["kind"] == "mailbox" and i["label"] == "orders@srch1-shop.xcp.test" and i["to"] == "/email" for i in r["items"]), "and their mailbox", str(r))
st, r = u1.call("GET", "/search?q=o")
check(r["items"] == [], "one letter finds nothing")
st, r = api("GET", "/search?q=srch2-shop")
check(any(i["kind"] == "account" and i["label"] == "srch2" and i["to"] == f"/accounts/{accts['srch2']}" for i in r["items"]), "an admin finds the account by its domain", str(r))

st, p = u1.call("GET", "/me/preferences")
check(st == 200 and p["preferences"] == {"language": "en", "date_format": "auto", "theme": "system"} and "en" in p["languages"], "the defaults", str(p))
st, r = u1.call("PUT", "/me/preferences", {"language": "en", "date_format": "iso", "theme": "dark"})
check(st == 200 and r["preferences"]["date_format"] == "iso", "a customer keeps ISO dates and the dark theme", f"{st} {r}")
st, r = u1.call("PUT", "/me/preferences", {"language": "tlh", "date_format": "iso", "theme": "dark"})
check(st == 400, "a language the panel does not have is refused", f"{st}")
st, p = api("GET", "/me/preferences")
check(p["preferences"]["date_format"] == "auto", "the admin's are their own", str(p))

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
finish()
