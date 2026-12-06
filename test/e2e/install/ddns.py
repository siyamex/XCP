#!/usr/bin/env python3
"""End-to-end test of dynamic DNS (USR-DNS-06, ADR-0070), run as root on a
server where XCP is installed: a host's token, with no session, points its
A and AAAA records at an address and PowerDNS answers with it; the same
address changes nothing; a new token ends the old one; wrong tokens are
counted; another account's owner and a sub-user without the DNS area get
nothing."""
import base64, http.client, random, subprocess, time, urllib.error, urllib.request

from xcpe2e import API, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "ddns test password 1234"
DOMAIN = "dd1.xcp.test"
HOST = f"home.{DOMAIN}"


def update(query="", headers=None, method="GET"):
    req = urllib.request.Request(API + "/ddns/update" + query, method=method, headers=headers or {})
    try:
        with urllib.request.urlopen(req, context=_ctx) as r:
            return r.status, r.read().decode().strip()
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()[:200]


def dig(name, typ):
    r = subprocess.run(["dig", "@127.0.0.1", "+short", "+time=2", "+tries=1", name, typ], capture_output=True, text=True)
    return r.stdout.split()


def wait_answer(name, typ, want, seconds=30):
    got = []
    for _ in range(seconds):
        got = dig(name, typ)
        if got == want:
            return True, got
        time.sleep(1)
    return False, got


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("dd1", "dd2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids, owners = {}, {}
for name, domain in (("dd1", DOMAIN), ("dd2", "dd2.xcp.test")):
    st, a = api("POST", "/accounts", {"username": name, "domain": domain, "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    ids[name] = a["id"]
    owners[name] = Session()
    owners[name].login(name, PW)
A1, o1, o2 = ids["dd1"], owners["dd1"], owners["dd2"]
st, z = o1.call("GET", f"/dns/zones?account_id={A1}")
ZONE = z["items"][0]["id"]

# Making a host.
st, bad = o1.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "*"})
check(st == 400, "a wildcard cannot be a dynamic name", f"{st}")
st, other = o2.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "x"})
check(st == 404, "another account's owner cannot make one here", f"{st}")
st, h = o1.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "home"})
check(st == 201 and h["token"].startswith("xddns_") and h["fqdn"] == HOST and h["ttl"] == 120, "the owner makes a dynamic name", f"{st} {h}")
token = h["token"]
st, lst = o1.call("GET", f"/accounts/{A1}/ddns")
check(st == 200 and len(lst["items"]) == 1 and token not in str(lst), "the list never shows the token", str(lst)[:200])
st, r = o1.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "home"})
check(st == 409, "the same name twice is refused", f"{st}")
st, r = o1.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "www"})
check(st == 409, "a name that has a record of another type is refused", f"{st} {r}")

# Updating, with no session.
st, body = update(f"?token={token}&ip=198.51.100.7")
check(st == 200 and body == "good 198.51.100.7", "an update points the name at the address", f"{st} {body}")
ok, got = wait_answer(HOST, "A", ["198.51.100.7"])
check(ok, "PowerDNS answers with it", str(got))
st, body = update(f"?token={token}&ip=198.51.100.7")
check(st == 200 and body == "nochg 198.51.100.7", "the same address again changes nothing", f"{st} {body}")
st, body = update(f"?token={token}&ip=198.51.100.8")
check(st == 429, "a second change within ten seconds is slowed down", f"{st} {body}")
time.sleep(11)
st, body = update("", {"Authorization": f"Bearer {token}"})
check(st == 400, "with no address it would use the one it came from, and this one is loopback: refused", f"{st} {body}")
check(dig(HOST, "A") == ["198.51.100.7"], "so the record is as it was", str(dig(HOST, "A")))
st, body = update(f"?ip=203.0.113.9", {"Authorization": "Bearer " + token})
check(st == 200 and body == "good 203.0.113.9", "a new address replaces it", f"{st} {body}")
ok, got = wait_answer(HOST, "A", ["203.0.113.9"])
check(ok, "and only that one is answered", str(got))
time.sleep(11)
basic = base64.b64encode(f"anyone:{token}".encode()).decode()
st, body = update("?ip6=2001:db8::7", {"Authorization": "Basic " + basic})
check(st == 200 and body == "good 203.0.113.9 2001:db8::7", "an IPv6 address makes the AAAA record, as a router sends the token (Basic)", f"{st} {body}")
ok, got = wait_answer(HOST, "AAAA", ["2001:db8::7"])
check(ok and dig(HOST, "A") == ["203.0.113.9"], "and the A record stays", f"{got} {dig(HOST, 'A')}")
st, body = update("?token=" + token + "&ip=not-an-address", method="POST")
check(st == 400, "a bad address is refused", f"{st} {body}")
st, lst = o1.call("GET", f"/accounts/{A1}/ddns")
hh = lst["items"][0]
check(hh["ip4"] == "203.0.113.9" and hh["ip6"] == "2001:db8::7" and hh["last_update_at"] and hh["last_source"] == "127.0.0.1", "the panel shows what it points at", str(hh))

# The zone's own records are untouched, and the update is audited.
check(bool(dig(DOMAIN, "MX")), "the domain's mail records are there still")
st, ev = api("GET", "/audit?action=dns.record&limit=20")
check(st == 200 and any(e["role"] == "system" and e["ip"] == "127.0.0.1" for e in ev["items"]), "the changes are in the audit log, with where they came from", str(ev)[:200])

# Tokens.
st, r = o2.call("POST", f"/ddns/{h['id']}/token")
check(st == 404, "another account's owner cannot renew it", f"{st}")
st, new = o1.call("POST", f"/ddns/{h['id']}/token")
check(st == 200 and new["token"] != token and new["token"].startswith("xddns_"), "a new token", f"{st}")
st, body = update(f"?token={token}&ip=198.51.100.50")
check(st == 401, "the old one is refused at once", f"{st} {body}")
token = new["token"]
st, r = o1.call("PUT", f"/ddns/{h['id']}", {"enabled": False})
check(st == 200 and not r["enabled"], "switched off", f"{st}")
st, body = update(f"?token={token}&ip=198.51.100.50")
check(st == 403, "a switched-off host is refused", f"{st} {body}")
st, r = o1.call("PUT", f"/ddns/{h['id']}", {"enabled": True, "ttl": 5})
check(st == 400, "a TTL under 60 is refused", f"{st}")
st, r = o1.call("PUT", f"/ddns/{h['id']}", {"enabled": True})
check(st == 200 and r["enabled"], "and on again", f"{st}")

# A sub-user: with the DNS area it manages them, without it nothing.
st, m = o1.call("POST", f"/accounts/{A1}/team", {"name": "dnsman", "password": PW, "permissions": ["dns"]})
st, m2 = o1.call("POST", f"/accounts/{A1}/team", {"name": "mailman", "password": PW, "permissions": ["email"]})
for who, want in (("dd1.dnsman", 200), ("dd1.mailman", 403)):
    s = Session()
    s.login(who, PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("GET", f"/accounts/{A1}/ddns")
    check(st == want, f"{who} lists them: {want}", f"{st}")
    st, r = s.call("POST", f"/ddns/{h['id']}/token")
    check(st == (200 if want == 200 else 403), f"{who} renews a token: {200 if want == 200 else 403}", f"{st}")
    if want == 200:
        token = r["token"]

# Removing it ends the token and leaves the record.
st, r = o1.call("DELETE", f"/ddns/{h['id']}")
check(st == 204, "the owner removes the host", f"{st}")
st, body = update(f"?token={token}&ip=198.51.100.50")
check(st == 401, "its token stops working", f"{st}")
check(dig(HOST, "A") == ["203.0.113.9"], "its record stays as it was", str(dig(HOST, "A")))

# Wrong tokens are counted per address. The guesses come from an address of its own in 127.0.0.0/8, also this
# machine, chosen anew each run, so that the lockout (five minutes) does not end this test, or a rerun of it.
GUESSER = f"127.{random.randint(1, 254)}.{random.randint(1, 254)}.{random.randint(2, 254)}"
def update_from(source, query):
    c = http.client.HTTPSConnection("127.0.0.1", 2443, context=_ctx, source_address=(source, 0), timeout=15)
    try:
        c.request("GET", "/api/v1/ddns/update" + query)
        return c.getresponse().status
    finally:
        c.close()


st, h2 = o1.call("POST", f"/accounts/{A1}/ddns", {"zone_id": ZONE, "name": "cam"})
codes = [update_from(GUESSER, "?token=xddns_wrong&ip=198.51.100.9") for _ in range(22)]
check(401 in codes and codes[-1] == 429, "after twenty wrong tokens that address is locked out", str(codes))
check(update_from(GUESSER, f"?token={h2['token']}&ip=198.51.100.9") == 429, "even with the right token")
st, body = update(f"?token={h2['token']}&ip=198.51.100.9")
check(st == 200 and body.startswith("good"), "while another address is not affected", f"{st} {body}")

clean()
finish()
