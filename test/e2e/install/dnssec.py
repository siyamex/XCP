#!/usr/bin/env python3
"""End-to-end test of DNSSEC (ADM-DNS-05, USR-DNS-05), run as root on a
server where XCP is installed: a customer signs their zone, PowerDNS then
answers with DNSKEY and RRSIG records, the panel shows a DS record that
matches the key, another customer cannot touch it, and turning it off
removes the keys."""
import subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "dnssec test password 1234"
DOMAIN = "sec1.xcp.test"


def dig(*args):
    return subprocess.run(["dig", "@127.0.0.1", "+norecurse", *args], capture_output=True, text=True, timeout=10).stdout


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("sec1", "sec2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user, dom in (("sec1", DOMAIN), ("sec2", "sec2.xcp.test")):
    st, a = api("POST", "/accounts", {"username": user, "domain": dom, "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login("sec1", PW)
u2.login("sec2", PW)
st, zs = u1.call("GET", f"/dns/zones?account_id={accts['sec1']}")
zone = zs["items"][0]
check(zone["dnssec"] is False, "a new zone is not signed", str(zone))
for _ in range(60):  # until PowerDNS serves the new zone
    if "SOA" in dig(DOMAIN, "SOA"):
        break
    time.sleep(0.5)
check("RRSIG" not in dig("+dnssec", DOMAIN, "A"), "no signatures yet")

st, r = u2.call("PUT", f"/dns/zones/{zone['id']}/dnssec", {"enabled": True})
check(st in (403, 404), "another customer cannot sign it", f"{st}")
st, r = u1.call("PUT", f"/dns/zones/{zone['id']}/dnssec", {"enabled": True})
check(st == 200 and r["enabled"] and r.get("job_id"), "the customer signs the zone", f"{st} {r}")
u1.wait_job(r["job_id"])
st, d = u1.call("GET", f"/dns/zones/{zone['id']}/dnssec")
ds = [x for k in d["keys"] for x in k["ds"]]
check(len(d["keys"]) == 1 and d["keys"][0]["algorithm"].upper().startswith("ECDSAP256") and len(ds) == 1, "one key and its DS record", str(d))
dnskey = dig("+dnssec", DOMAIN, "DNSKEY")
check("DNSKEY\t257 3 13" in dnskey.replace("  ", "\t") or " DNSKEY 257 3 13 " in dnskey or "257 3 13" in dnskey, "PowerDNS answers the DNSKEY", dnskey[-400:])
check("RRSIG" in dig("+dnssec", DOMAIN, "A"), "and signs the answers", dig("+dnssec", DOMAIN, "A")[-400:])
# The DS shown must be the key's: dnssec-dsfromkey makes it from the DNSKEY.
keyfile = subprocess.run(["dig", "@127.0.0.1", "+noall", "+answer", DOMAIN, "DNSKEY"], capture_output=True, text=True).stdout
import shutil
made = subprocess.run(["dnssec-dsfromkey", "-2", "-f", "-", DOMAIN], input=keyfile, capture_output=True, text=True) if shutil.which("dnssec-dsfromkey") else None
if made and made.returncode == 0 and made.stdout.strip():
    want = made.stdout.split()[-1].lower()
    check(want in ds[0].lower(), "the DS record matches the key", f"{made.stdout} vs {ds}")
else:
    print("NOTE dnssec-dsfromkey not here; the DS digest is not cross-checked")

st, r = u1.call("PUT", f"/dns/zones/{zone['id']}/dnssec", {"enabled": False})
u1.wait_job(r["job_id"])
check("RRSIG" not in dig("+dnssec", DOMAIN, "A") and "257 3 13" not in dig(DOMAIN, "DNSKEY"), "off: no keys, no signatures")
st, r = api("GET", "/audit?action=dns.dnssec&limit=5")
check(len(r["items"]) >= 2, "the changes are audited", str(r)[:200])

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
finish()
