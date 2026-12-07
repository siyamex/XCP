#!/usr/bin/env python3
"""End-to-end test of a reseller's shared address (RSL-IP-02, ADR-0080), run as
root on a server where XCP is installed: an address on a dummy interface is
delegated to a reseller, who makes it the address of all their customers'
websites that have none of their own: PowerDNS answers it for the customer's
domain and a new one (unit-tested), the admin's own customers keep the server's, the
address cannot be taken back or removed while it is in use, a customer cannot
choose it, and going back moves everything to the server's address again."""
import subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "shared ip test password 1234"
DEV, ADDR = "xcpe2e2", "198.51.100.89"


def dig(name):
    out = subprocess.run(["dig", "@127.0.0.1", "+norecurse", "+short", name, "A"], capture_output=True, text=True).stdout.split()
    return out[0] if out else ""


def until(name, want, seconds=40):
    got = ""
    for _ in range(seconds * 2):
        got = dig(name)
        if got == want:
            return True, got
        time.sleep(0.5)
    return False, got


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("sip1", "sip2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, o = api("GET", "/server/ips")
    for ip in (o or {}).get("items", []):
        if ip["address"] == ADDR:
            if ip.get("main") and ip.get("reseller"):
                api("PUT", "/server/ips/main", {"reseller_id": ip["reseller"]["id"], "ipv4": "", "ipv6": ""})
            api("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": ""})
            api("DELETE", f"/server/ips/{ip['id']}")
    subprocess.run(["ip", "link", "del", DEV], capture_output=True)


clean()
r = subprocess.run(["sh", "-c", f"ip link add {DEV} type dummy && ip addr add {ADDR}/32 dev {DEV} && ip link set {DEV} up"], capture_output=True, text=True)
if r.returncode != 0:
    print("NOTE cannot add a dummy interface here; checks skipped:", r.stderr.strip())
    finish()
    raise SystemExit(0)
st, ip = api("POST", "/server/ips", {"address": ADDR, "note": "shared for a reseller"})
check(st == 201, "an extra address", f"{st} {ip}")

st, rs = api("GET", "/resellers")
have = {x["username"]: x for x in rs["items"]}
if "sipr" not in have:
    st, x = api("POST", "/resellers", {"username": "sipr", "password": PW, "email": "sipr@example.test",
                                        "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, "a reseller", f"{st} {x}")
    have["sipr"] = x
res = Session()
res.login("sipr", PW)


def customer(s, user):
    st, fl = s.call("GET", "/feature-lists")
    st, pk = s.call("GET", "/packages")
    p = next((x for x in pk["items"] if x["name"] == "SIP"), None)
    if not p:
        limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
        limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
        st, p = s.call("POST", "/packages", {"name": "SIP", "feature_list_id": fl["items"][0]["id"], "limits": limits})
    st, a = s.call("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": p["id"], "password": PW})
    check(st == 202, f"customer {user}", f"{st} {a}")
    s.wait_job(a["job_id"])
    return a


mine = customer(res, "sip1")
st, pk = api("GET", "/packages")
dpkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, adm = api("POST", "/accounts", {"username": "sip2", "domain": "sip2.xcp.test", "package_id": dpkg, "password": PW})
wait_job(adm["job_id"])
before = dig("sip1.xcp.test")
check(before != "" and before != ADDR, "the customer's domain points to the server's address first", before)

# Not delegated yet: the reseller cannot choose it.
st, o = api("GET", "/server/ips")
pool = next(x for x in o["items"] if x["address"] == ADDR)
st, r = res.call("PUT", "/server/ips/main", {"ipv4": pool["id"], "ipv6": ""})
check(st == 400, "an address that is not delegated is refused", f"{st}")
st, r = api("PUT", f"/server/ips/{pool['id']}/reseller", {"reseller_id": have["sipr"]["id"]})
check(st == 200, "the address is delegated", f"{st} {r}")

# Choose it.
st, r = res.call("PUT", "/server/ips/main", {"ipv4": pool["id"], "ipv6": ""})
check(st == 200 and r["records_moved"] >= 1, "the reseller makes it the shared address", f"{st} {r}")
ok, got = until("sip1.xcp.test", ADDR)
check(ok, "PowerDNS answers it for the customer's domain", got)
check(dig("sip2.xcp.test") == before, "the admin's customer keeps the server's address", dig("sip2.xcp.test"))
st, lst = res.call("GET", "/server/ips")
check(any(x["address"] == ADDR and x["main"] for x in lst["items"]), "the list marks it", str(lst)[:200])

cust = Session()
cust.login("sip1", PW)

# In use: not taken back, not removed.
st, r = api("PUT", f"/server/ips/{pool['id']}/reseller", {"reseller_id": ""})
check(st == 409, "it is not taken back while it is the shared address", f"{st}")
st, r = api("DELETE", f"/server/ips/{pool['id']}")
check(st == 409, "nor removed", f"{st}")
st, r = cust.call("PUT", "/server/ips/main", {"ipv4": "", "ipv6": ""})
check(st == 403, "a customer cannot choose", f"{st}")

# Back.
st, r = res.call("PUT", "/server/ips/main", {"ipv4": "", "ipv6": ""})
check(st == 200 and r["records_moved"] >= 1, "the reseller goes back to the server's address", f"{st} {r}")
ok, got = until("sip1.xcp.test", before)
check(ok, "and the customer's domain follows", got)
st, r = api("PUT", f"/server/ips/{pool['id']}/reseller", {"reseller_id": ""})
check(st == 200, "now it can be taken back", f"{st}")

clean()
finish()
