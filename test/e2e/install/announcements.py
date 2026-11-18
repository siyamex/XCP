#!/usr/bin/env python3
"""End-to-end test of dashboard announcements (ADM-UI-03, ADR-0045), run as
root on a server where XCP is installed: the admin writes to customers,
resellers or everyone, a reseller to its own customers; each reader sees what
is meant for it and has started, and can hide it; only the writer changes or
removes one."""
import datetime

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "announce test password 1234"
TAG = "e2e-ann "


def clean():
    for s in sessions:
        st, mine = s.call("GET", "/announcements")
        for a in (mine or {}).get("items", []):
            if a["title"].startswith(TAG):
                s.call("DELETE", f"/announcements/{a['id']}")
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("anc1", "anc2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


def titles(s):
    st, r = s.call("GET", "/me/announcements")
    return [a["title"] for a in r["items"] if a["title"].startswith(TAG)] if st == 200 else f"status {st}"


def iso(minutes):
    return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(minutes=minutes)).strftime("%Y-%m-%dT%H:%M:%SZ")


sessions = [admin_session]
st, rs = api("GET", "/resellers")
res = next((r for r in rs["items"] if r["username"] == "anr1"), None)
if not res:
    st, res = api("POST", "/resellers", {"username": "anr1", "password": PW, "email": "anr1@example.test",
                                          "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller for the test", f"{st} {res}")
reseller = Session()
reseller.login("anr1", PW)
sessions.append(reseller)
clean()

st, fl = reseller.call("GET", "/feature-lists")
st, pk = reseller.call("GET", "/packages")
rpkg = next((p for p in pk["items"] if p["name"] == "Ann"), None)
if not rpkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, rpkg = reseller.call("POST", "/packages", {"name": "Ann", "feature_list_id": fl["items"][0]["id"], "limits": limits})
st, c = reseller.call("POST", "/accounts", {"username": "anc2", "domain": "anc2.xcp.test", "package_id": rpkg["id"], "password": PW})
wait_job(c["job_id"])
st, pk = api("GET", "/packages")
st, c = api("POST", "/accounts", {"username": "anc1", "domain": "anc1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(c["job_id"])
direct, resold = Session(), Session()
direct.login("anc1", PW)
resold.login("anc2", PW)

# Writing.
st, a_cust = api("POST", "/announcements", {"audience": "customers", "level": "info", "title": TAG + "to customers", "body": "Hello\nall"})
check(st == 201 and a_cust["state"] == "shown", "the admin writes to customers", f"{st} {a_cust}")
st, a_res = api("POST", "/announcements", {"audience": "resellers", "level": "info", "title": TAG + "to resellers"})
st, a_all = api("POST", "/announcements", {"audience": "all", "level": "warning", "title": TAG + "maintenance", "ends_at": iso(60)})
st, a_later = api("POST", "/announcements", {"audience": "all", "level": "info", "title": TAG + "later", "starts_at": iso(60)})
check(st == 201 and a_later["state"] == "scheduled", "an announcement can wait for its start", f"{st} {a_later}")
st, e = api("POST", "/announcements", {"audience": "all", "level": "info", "title": TAG + "bad", "starts_at": iso(10), "ends_at": iso(5)})
check(st == 400, "an end before the start is refused", f"{st} {e}")
st, e = reseller.call("POST", "/announcements", {"audience": "all", "level": "info", "title": TAG + "x"})
check(st == 400, "a reseller cannot write to everyone", f"{st} {e}")
st, r_own = reseller.call("POST", "/announcements", {"audience": "customers", "level": "info", "title": TAG + "from the reseller"})
check(st == 201, "a reseller writes to its customers", f"{st} {r_own}")
st, e = direct.call("POST", "/announcements", {"audience": "customers", "level": "info", "title": TAG + "x"})
check(st == 403, "a customer cannot write one", f"{st}")

# Reading.
check(titles(direct) == [TAG + "maintenance", TAG + "to customers"], "the admin's customer sees the admin's", str(titles(direct)))
check(titles(resold) == [TAG + "maintenance", TAG + "from the reseller", TAG + "to customers"], "the reseller's customer sees its reseller's too", str(titles(resold)))
check(titles(reseller) == [TAG + "maintenance", TAG + "to resellers"], "the reseller sees what is for resellers", str(titles(reseller)))
check(titles(admin_session) == [], "the admin's dashboard has none")

# Hiding.
st, _ = direct.call("POST", f"/me/announcements/{a_all['id']}/dismiss")
check(st == 204, "a customer hides one", f"{st}")
check(titles(direct) == [TAG + "to customers"] and TAG + "maintenance" in titles(resold), "it is hidden for that customer only", f"{titles(direct)} {titles(resold)}")
st, _ = direct.call("POST", f"/me/announcements/{r_own['id']}/dismiss")
check(st == 404, "one not meant for the customer cannot be hidden", f"{st}")
st, mine = api("GET", "/announcements")
m = next(a for a in mine["items"] if a["id"] == a_all["id"])
check(m["dismissed"] == 1, "the writer sees how many hid it", str(m))

# Only the writer changes or removes it.
st, _ = api("DELETE", f"/announcements/{r_own['id']}")
check(st == 404, "the admin cannot remove a reseller's", f"{st}")
st, ch = reseller.call("PUT", f"/announcements/{r_own['id']}", {"audience": "customers", "level": "warning", "title": TAG + "from the reseller, changed"})
check(st == 200 and ch["level"] == "warning", "the reseller changes its own", f"{st} {ch}")
check(titles(resold)[0] == TAG + "from the reseller, changed" or TAG + "from the reseller, changed" in titles(resold), "the change shows", str(titles(resold)))
st, _ = reseller.call("DELETE", f"/announcements/{r_own['id']}")
check(st == 204 and TAG + "from the reseller, changed" not in titles(resold), "and removes it", f"{st}")

clean()
finish()
