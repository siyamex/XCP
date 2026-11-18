#!/usr/bin/env python3
"""End-to-end test of IP management (ADM-IP-01..03, ADR-0043), run as root on
a server where XCP is installed: an extra address on a dummy interface is
registered (main and missing addresses are refused), dedicated to an account
(its vhosts listen there and are the site of that address, still reachable by
name on the shared one; PowerDNS serves the website names at the new address
and mail at the main one), refused for removal while in use, given back and
removed."""
import os, subprocess, time, urllib.request

from xcpe2e import admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "ip test password 12345"
DEV, ADDR = "xcpe2e0", "198.51.100.77"
VHOST = "/etc/apache2/xcp/vhosts/ipt1.conf"


def dig(name, typ="A"):
    out = subprocess.run(["dig", "@127.0.0.1", "+norecurse", "+short", name, typ], capture_output=True, text=True, timeout=10).stdout
    return sorted(l for l in out.split() if l)


def until(cond, timeout=30):
    end = time.time() + timeout
    while not cond() and time.time() < end:
        time.sleep(0.5)
    return cond()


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
        if a["username"] in ("ipt1", "ipt2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, o = api("GET", "/server/ips")
    for ip in (o or {}).get("items", []):
        if ip["address"] == ADDR:
            api("DELETE", f"/server/ips/{ip['id']}")
    subprocess.run(["ip", "link", "del", DEV], capture_output=True)


clean()
r = subprocess.run(["sh", "-c", f"ip link add {DEV} type dummy && ip addr add {ADDR}/32 dev {DEV} && ip link set {DEV} up"], capture_output=True, text=True)
if r.returncode != 0:
    print("NOTE cannot add a dummy interface here; IP checks skipped:", r.stderr.strip())
    finish()
    raise SystemExit(0)

st, o = api("GET", "/server/ips")
check(st == 200 and ADDR in o["unused"], "an interface address shows as unused", f"{st} {o}")
main = o["main"]["ipv4"]
st, e = api("POST", "/server/ips", {"address": "198.51.100.78"})
check(st == 400 and "not_on_server" in str(e), "an address not on the server is refused", f"{st} {e}")
if main:
    st, e = api("POST", "/server/ips", {"address": main})
    check(st == 400, "the main address is refused", f"{st} {e}")
st, ip = api("POST", "/server/ips", {"address": ADDR, "note": "e2e"})
check(st == 201 and ip["on_server"] and ip["account"] is None, "an extra address is added", f"{st} {ip}")
st, e = api("POST", "/server/ips", {"address": ADDR})
check(st == 400, "the same address twice is refused", f"{st} {e}")

st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")
accts = {}
for user in ("ipt1", "ipt2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default["id"], "password": PW})
    j = wait_job(a["job_id"])
    check(j["status"] == "succeeded", f"account {user}", j.get("error", ""))
    accts[user] = a["id"]
    as_user(user, f"/home/{user}/public_html/index.html", f"site of {user}\n")

st, res = api("PUT", f"/accounts/{accts['ipt1']}/ips", {"ipv4": ip["id"]})
check(st == 200 and res.get("job_id") and res["records_moved"] >= 1, "the address is dedicated to ipt1", f"{st} {res}")
j = wait_job(res["job_id"])
check(j["status"] == "succeeded", "the websites are set up again", j.get("error", ""))
conf = open(VHOST).read()
check(f"<VirtualHost {ADDR}:80 *:80>" in conf, "ipt1's vhosts listen on the address too", conf[:300])
check("site of ipt1" in get(ADDR, "anything.example"), "the address shows ipt1's site for any name", get(ADDR, "anything.example")[:100])
check("site of ipt1" in get(ADDR, "ipt2.xcp.test"), "another account's name on the address gets ipt1's site, not ipt2's", get(ADDR, "ipt2.xcp.test")[:100])
check("site of ipt1" in get("127.0.0.1", "ipt1.xcp.test"), "ipt1 is still reached by name on the shared address")
check("site of ipt2" in get("127.0.0.1", "ipt2.xcp.test"), "other accounts on the shared address are unaffected")
check(until(lambda: dig("ipt1.xcp.test") == [ADDR]), "DNS serves ipt1's domain at the dedicated address", str(dig("ipt1.xcp.test")))
if main:
    check(dig("mail.ipt1.xcp.test") == [main], "mail stays on the main address", str(dig("mail.ipt1.xcp.test")))
    check(dig("ipt2.xcp.test") == [main], "another account's domain is unchanged", str(dig("ipt2.xcp.test")))

st, e = api("PUT", f"/accounts/{accts['ipt2']}/ips", {"ipv4": ip["id"]})
check(st == 400 and "taken" in str(e), "another account cannot have it", f"{st} {e}")
st, e = api("DELETE", f"/server/ips/{ip['id']}")
check(st == 409, "an address in use cannot be removed", f"{st} {e}")
st, o = api("GET", "/server/ips")
mine = next(i for i in o["items"] if i["id"] == ip["id"])
check(mine["account"] and mine["account"]["username"] == "ipt1", "the list says who has it", str(mine))

# Shared again.
st, res = api("PUT", f"/accounts/{accts['ipt1']}/ips", {})
check(st == 200 and res.get("job_id"), "ipt1 goes back to the shared address", f"{st} {res}")
wait_job(res["job_id"])
check(ADDR not in open(VHOST).read(), "the vhosts no longer name the address")
if main:
    check(until(lambda: dig("ipt1.xcp.test") == [main]), "DNS serves ipt1's domain at the main address again", str(dig("ipt1.xcp.test")))
st, e = api("DELETE", f"/server/ips/{ip['id']}")
check(st == 204, "the free address is removed", f"{st} {e}")

clean()
finish()
