#!/usr/bin/env python3
"""End-to-end test of the DNS cluster (ADM-DNS-06, ADR-0108), run as root on a server where XCP and
PowerDNS are installed. No second server is needed: the secondary is a documentation address that
never answers. Adding it makes the zones PowerDNS "Master" zones that notify it and let it transfer
(read back from PowerDNS's own API), its name joins the zones' NS records (and is not saved with the
DNS settings), a bad address is refused, the status look reports the secondary as not answering,
switching it off or removing it makes the zones Native again, and only the admin may use any of it."""
import json, time, urllib.request

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "dns cluster test password 1234"
SEC = "198.51.100.7"
NS = "ns-e2e.cluster-e2e.net"
PDNS = "http://127.0.0.1:8081/api/v1/servers/localhost"
KEY = open("/etc/xcp/secrets/pdns-api-key").read().strip()


def pdns(path):
    req = urllib.request.Request(PDNS + path, headers={"X-API-Key": KEY})
    with urllib.request.urlopen(req, timeout=10) as r:
        return json.loads(r.read() or b"null")


def zone_state(name):
    z = pdns(f"/zones/{name}.")
    metas = {m["kind"]: sorted(m["metadata"]) for m in pdns(f"/zones/{name}./metadata")}
    ns = sorted(r["content"] for rs in z["rrsets"] if rs["type"] == "NS" and rs["name"] == name + "." for r in rs["records"])
    return z["kind"], metas, ns


def wait_state(name, pred, secs=60):
    end = time.time() + secs
    last = None
    while time.time() < end:
        try:
            last = zone_state(name)
            if pred(*last):
                return last
        except Exception as e:  # the zone may not be there yet
            last = str(e)
        time.sleep(1)
    return last


def clean():
    st, c = api("GET", "/server/dns-cluster")
    for s in c.get("items", []) if st == 200 else []:
        api("DELETE", f"/server/dns-cluster/{s['id']}")
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] == "dcz1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "dcz1"})
            wait_job(t["job_id"])


clean()
try:
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, a = api("POST", "/accounts", {"username": "dcz1", "domain": "dcz1.xcp.test", "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    Z = "dcz1.xcp.test"
    first = wait_state(Z, lambda k, m, n: True)
    check(isinstance(first, tuple) and first[0] == "Native" and not first[1].get("ALSO-NOTIFY"), "a zone is Native without secondaries", str(first))
    st, set0 = api("GET", "/server/dns")
    check(st == 200 and isinstance(set0.get("nameservers"), list), "the DNS settings are read", f"{st}")

    for body, what in (({"name": "x", "address": "ns.example.net"}, "a host name as the address"), ({"name": "x", "address": "127.0.0.1"}, "a loopback address"),
                       ({"name": "x", "address": "0.0.0.0"}, "an unspecified address"), ({"address": SEC}, "no name"),
                       ({"name": "x", "address": SEC, "ns_name": "bad name"}, "a bad name server name")):
        st, r = api("POST", "/server/dns-cluster", body)
        check(st in (400, 409), f"{what} is refused", f"{st} {r}")
    st, c = api("GET", "/server/dns-cluster")
    check(st == 200 and c["items"] == [] and c["max"] == 8 and c["primary_ips"], "no secondary at first, and this server's addresses are listed", f"{st} {c}")
    own = c["primary_ips"][0]
    st, r = api("POST", "/server/dns-cluster", {"name": "me", "address": own})
    check(st == 409 and r.get("code") == "own_address", "this server's own address is refused", f"{st} {r}")

    st, c = api("POST", "/server/dns-cluster", {"name": "E2E Secondary", "address": SEC, "ns_name": NS})
    check(st == 201 and len(c["items"]) == 1 and c["queued"] >= 1, "a secondary is added and the zones queued", f"{st} {c}")
    sid = c["items"][0]["id"]
    got = wait_state(Z, lambda k, m, n: k == "Master" and m.get("ALSO-NOTIFY") == [SEC])
    check(isinstance(got, tuple) and got[0] == "Master", "the zone is a Master zone", str(got))
    check(isinstance(got, tuple) and got[1].get("ALSO-NOTIFY") == [SEC] and got[1].get("ALLOW-AXFR-FROM") == [SEC], "that notifies and lets the secondary transfer", str(got))
    check(isinstance(got, tuple) and NS + "." in got[2], "its name is a name server of the zone", str(got))
    st, set1 = api("GET", "/server/dns")
    check(st == 200 and NS not in str(set1.get("nameservers")) and set1.get("nameservers") == set0.get("nameservers"), "and is not saved with the DNS settings", str(set1)[:200])
    st, r = api("POST", "/server/dns-cluster", {"name": "E2E Secondary", "address": "198.51.100.8"})
    check(st == 409 and r.get("code") == "name_taken", "the same name twice is refused", f"{st} {r}")
    st, r = api("POST", "/server/dns-cluster", {"name": "Other", "address": SEC})
    check(st == 409 and r.get("code") == "address_taken", "the same address twice is refused", f"{st} {r}")

    st, s = api("GET", f"/server/dns-cluster/{sid}/status")
    check(st == 200 and s["zones"] >= 1 and s["in_sync"] == 0 and s["unreachable"] + s["missing"] + s["behind"] == s["zones"], "the status look finds the secondary not in sync", f"{st} {str(s)[:300]}")
    check(any(i["zone"] == Z and i["state"] == "unreachable" for i in s["items"]), "and says the zone gets no answer there", str(s["items"])[:200])

    st, r = api("PUT", f"/server/dns-cluster/{sid}", {"enabled": False})
    check(st == 200 and r["items"][0]["enabled"] is False, "the secondary is switched off", f"{st} {r}")
    got = wait_state(Z, lambda k, m, n: k == "Native" and not m.get("ALSO-NOTIFY"))
    check(isinstance(got, tuple) and got[0] == "Native" and NS + "." not in got[2], "the zone is Native again and the name server gone", str(got))
    st, r = api("PUT", f"/server/dns-cluster/{sid}", {"enabled": True})
    got = wait_state(Z, lambda k, m, n: k == "Master")
    check(isinstance(got, tuple) and got[0] == "Master", "switched on again", str(got))

    # Customers have none of it.
    cust = Session()
    cust.login("dcz1", PW)
    for method, path, body in (("GET", "/server/dns-cluster", None), ("POST", "/server/dns-cluster", {"name": "x", "address": "198.51.100.9"}),
                               ("PUT", f"/server/dns-cluster/{sid}", {"enabled": False}), ("DELETE", f"/server/dns-cluster/{sid}", None),
                               ("GET", f"/server/dns-cluster/{sid}/status", None)):
        st, r = cust.call(method, path, body)
        check(st == 403, f"a customer cannot {method} {path}", f"{st}")

    st, r = api("DELETE", f"/server/dns-cluster/{sid}")
    check(st == 200 and r["items"] == [], "the secondary is removed", f"{st} {r}")
    got = wait_state(Z, lambda k, m, n: k == "Native" and not m.get("ALLOW-AXFR-FROM"))
    check(isinstance(got, tuple) and got[0] == "Native" and not got[1].get("ALLOW-AXFR-FROM"), "and the zone is Native, with no transfer allowed", str(got))
    st, r = api("DELETE", f"/server/dns-cluster/{sid}")
    check(st == 404, "removing it twice is not found", f"{st}")
finally:
    clean()
finish()
