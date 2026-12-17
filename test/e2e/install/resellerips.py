#!/usr/bin/env python3
"""End-to-end test of reseller IP delegation (ADM-RSL-04, RSL-IP-01), run as
root on a server where XCP is installed: an address on a dummy interface is
delegated to a reseller, who sees only it and dedicates it to their own
customer (whose site then answers there); another reseller and the admin's
own accounts cannot have it; it is taken back once free."""
import subprocess, time, urllib.request

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "reseller ip test password 1234"
DEV, ADDR = "xcpe2e1", "198.51.100.88"


def get(ip, host):
    req = urllib.request.Request(f"http://{ip}/", headers={"Host": host})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.read().decode(errors="replace")
    except Exception as e:  # noqa: BLE001
        return f"error {e}"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("rip1", "rip2", "rip3"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, o = api("GET", "/server/ips")
    for ip in (o or {}).get("items", []):
        if ip["address"] == ADDR:
            api("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": ""})
            api("DELETE", f"/server/ips/{ip['id']}")
    subprocess.run(["ip", "link", "del", DEV], capture_output=True)


clean()
r = subprocess.run(["sh", "-c", f"ip link add {DEV} type dummy && ip addr add {ADDR}/32 dev {DEV} && ip link set {DEV} up"], capture_output=True, text=True)
if r.returncode != 0:
    print("NOTE cannot add a dummy interface here; checks skipped:", r.stderr.strip())
    finish()
    raise SystemExit(0)
st, ip = api("POST", "/server/ips", {"address": ADDR, "note": "for resellers"})
check(st == 201, "an extra address", f"{st} {ip}")

st, rs = api("GET", "/resellers")
have = {x["username"]: x for x in rs["items"]}
resellers = {}
for name in ("ripr1", "ripr2"):
    if name in have:
        resellers[name] = have[name]
        continue
    st, x = api("POST", "/resellers", {"username": name, "password": PW, "email": name + "@example.test",
                                        "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
    check(st == 201, f"reseller {name}", f"{st} {x}")
    resellers[name] = x
r1, r2 = Session(), Session()
r1.login("ripr1", PW)
r2.login("ripr2", PW)


def customer(s, user):
    st, fl = s.call("GET", "/feature-lists")
    st, pk = s.call("GET", "/packages")
    p = next((x for x in pk["items"] if x["name"] == "RIP"), None)
    if not p:
        limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
        limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
        st, p = s.call("POST", "/packages", {"name": "RIP", "feature_list_id": fl["items"][0]["id"], "limits": limits})
    st, a = s.call("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": p["id"], "password": PW})
    check(st == 202, f"customer {user}", f"{st} {a}")
    s.wait_job(a["job_id"])
    return a


c1, c2 = customer(r1, "rip1"), customer(r2, "rip2")
for _ in range(10):  # an answer that is not the list (a busy panel) is looked at again, and said when it stays
    st, pk = api("GET", "/packages")
    if st == 200:
        break
    time.sleep(2)
check(st == 200, "the admin lists the packages", f"{st} {pk}")
st, own = api("POST", "/accounts", {"username": "rip3", "domain": "rip3.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(own["job_id"])

st, o = r1.call("GET", "/server/ips")
check(st == 200 and o["items"] == [] and o["unused"] == [], "a reseller sees no address before", str(o))
st, r = r1.call("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": resellers["ripr1"]["id"]})
check(st == 403, "a reseller cannot delegate", f"{st}")
st, v = api("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": resellers["ripr1"]["id"]})
check(st == 200 and v["reseller"]["username"] == "ripr1", "the admin delegates it to ripr1", f"{st} {v}")
st, o = r1.call("GET", "/server/ips")
check(len(o["items"]) == 1 and o["items"][0]["address"] == ADDR, "ripr1 sees it", str(o))
st, o = r2.call("GET", "/server/ips")
check(o["items"] == [], "ripr2 does not")

st, r = r2.call("PUT", f"/accounts/{c2['id']}/ips", {"ipv4": ip["id"], "ipv6": ""})
check(st == 400, "ripr2 cannot give it to their customer", f"{st} {r}")
st, r = api("PUT", f"/accounts/{own['id']}/ips", {"ipv4": ip["id"], "ipv6": ""})
check(st == 400 and "delegated" in str(r), "nor can the admin give it to their own account", f"{st} {r}")
st, r = r1.call("PUT", f"/accounts/{c2['id']}/ips", {"ipv4": ip["id"], "ipv6": ""})
check(st == 404, "ripr1 cannot reach ripr2's customer", f"{st}")
st, r = r1.call("PUT", f"/accounts/{c1['id']}/ips", {"ipv4": ip["id"], "ipv6": ""})
check(st == 200 and r.get("job_id"), "ripr1 dedicates it to their customer", f"{st} {r}")
r1.wait_job(r["job_id"])
time.sleep(1)
check("rip1.xcp.test" in get(ADDR, "anything.example"), "the customer's site is the address's site")

st, r = api("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": ""})
check(st == 409, "it cannot be taken back while the customer has it", f"{st} {r}")
st, r = r1.call("PUT", f"/accounts/{c1['id']}/ips", {"ipv4": "", "ipv6": ""})
r1.wait_job(r["job_id"])
st, v = api("PUT", f"/server/ips/{ip['id']}/reseller", {"reseller_id": ""})
check(st == 200 and v["reseller"] is None, "taken back once free", f"{st} {v}")

clean()
finish()
