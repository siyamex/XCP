#!/usr/bin/env python3
"""End-to-end test of the maintenance page (USR-WEB-12, ADR-0071), run as
root on a server where XCP is installed: with it on, Apache answers every
request with 503, the page and a Retry-After, except for the addresses that
are let in and the certificate checks; an alias follows its domain; saving
other web settings does not switch it off; a sub-user needs the websites
area; turning it off opens the site again."""
import http.client, os, subprocess, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "maintenance test password 1234"
HOST = "mt1.xcp.test"
ALIAS = "mt1alias.xcp.test"


def get(host, path="/"):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": host})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    headers = {k.lower(): v for k, v in r.getheaders()}
    c.close()
    return r.status, headers, body


def until(cond, what, seconds=30):
    last = None
    for _ in range(seconds * 2):
        last = cond()
        if last:
            return True, last
        time.sleep(0.5)
    return False, last


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "mt1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mt1"})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "mt1", "domain": HOST, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("mt1", PW)
st, doms = owner.call("GET", f"/accounts/{A1}/domains")
primary = doms["items"][0]["id"]
st, al = api("POST", f"/accounts/{A1}/domains", {"kind": "alias", "name": ALIAS, "parent_id": primary})  # as admin: a customer must verify a domain under xcp.test
check(st == 202, "an alias of the domain is added", f"{st} {al}")
wait_job(al["job_id"])
as_user("mt1", "/home/mt1/public_html/index.html", "hello-site\n")
ok, got = until(lambda: get(HOST)[0] == 200 and "hello-site" in get(HOST)[2], "the site answers")
check(ok, "the site answers before maintenance", str(got))


def maintenance(**kw):
    body = {"enabled": True, "title": "", "message": "", "retry_minutes": 0, "allow": []}
    body.update(kw)
    st, r = owner.call("PUT", f"/domains/{primary}/maintenance", body)
    if st == 202:
        wait_job(r["job_id"])
    return st, r


# Refusals first.
for what, body in {"everyone let in": {"allow": ["0.0.0.0/0"]}, "a name as an address": {"allow": ["home"]}, "retry too long": {"retry_minutes": 5000},
                   "long title": {"title": "x" * 200}}.items():
    st, r = maintenance(**body)
    check(st == 400, f"{what} is refused", f"{st} {r}")
st, r = owner.call("PUT", f"/domains/{al['id']}/maintenance", {"enabled": True, "title": "", "message": "", "retry_minutes": 0, "allow": []})
check(st == 400, "an alias has no maintenance of its own", f"{st}")

# On, with an address that is not ours let in.
st, r = maintenance(allow=["203.0.113.9"])
check(st == 202 and r["maintenance"]["enabled"] and r["maintenance"]["title"] == "Back soon" and r["maintenance"]["retry_minutes"] == 60, "the owner turns it on, with the default texts", f"{st} {r}")
ok, got = until(lambda: get(HOST)[0] == 503, "503")
check(ok, "visitors get 503", str(got))
code, h, body = get(HOST)
check("Back soon" in body and "down for maintenance" in body and body.lstrip().lower().startswith("<!doctype html"), "with the page", body[:200])
check(h.get("retry-after") == "3600", "and a Retry-After of an hour", str(h))
code, h, body = get(HOST, "/some/deep/path.php?x=1")
check(code == 503 and "Back soon" in body, "every path, PHP included, gets it")
code, h, body = get(HOST, "/.well-known/acme-challenge/token")
check(code != 503, "except the certificate checks", f"{code}")
code, h, body = get(ALIAS)
check(code == 503, "the alias of the domain is in maintenance too", f"{code}")
code, h, body = get("mt1.xcp.test:80")
check(code == 503, "also with the port in the host name", f"{code}")
st, w = owner.call("GET", f"/domains/{primary}/web")
check(st == 200 and w["maintenance"]["enabled"], "the settings show it", str(w.get("maintenance")))

# Another setting saved from the general form leaves it on.
body = {k: w[k] for k in ("error_pages", "hotlink", "blocked", "compress", "cache_rules", "indexes", "hsts") if k in w}
body["compress"] = True
st, r = owner.call("PUT", f"/domains/{primary}/web", body)
check(st == 202, "the general web form saves", f"{st} {r}")
wait_job(r["job_id"])
st, w = owner.call("GET", f"/domains/{primary}/web")
check(w["maintenance"]["enabled"] and w["compress"], "and does not switch it off", str(w.get("maintenance")))
check(get(HOST)[0] == 503, "the site is still closed")

# The text: shown escaped, in one line.
st, r = maintenance(title='Back <b>soon</b> "really" \\ ok', message="Done at 10:00 & 100% sure.\nThanks", retry_minutes=15, allow=["203.0.113.9"])
check(st == 202 and r["maintenance"]["message"] == "Done at 10:00 & 100% sure. Thanks", "a changed text is saved as one line", f"{st} {r}")
ok, got = until(lambda: "really" in get(HOST)[2], "new text")
code, h, body = get(HOST)
check(ok and "&lt;b&gt;soon&lt;/b&gt;" in body and "<b>soon" not in body and "100% sure" in body and "&amp;" in body, "it is escaped on the page", body[300:700])
check(h.get("retry-after") == "900", "the Retry-After follows", str(h.get("retry-after")))

# Let an address in: this machine, as an address and as a network.
st, r = maintenance(allow=["127.0.0.1"])
ok, got = until(lambda: get(HOST)[0] == 200, "open for us")
code, h, body = get(HOST)
check(ok and "hello-site" in body, "an allowed address sees the site as usual", f"{code}")
st, r = maintenance(allow=["198.51.100.0/24", "127.0.0.0/8"])
ok, got = until(lambda: get(HOST)[0] == 200, "open for the network")
check(ok, "so does one in an allowed network", str(got))
st, r = maintenance(allow=["198.51.100.0/24", "2001:db8::/32"])
ok, got = until(lambda: get(HOST)[0] == 503, "closed again")
check(ok, "and not one outside it", str(got))

# A sub-user needs the websites area.
st, m = owner.call("POST", f"/accounts/{A1}/team", {"name": "web", "password": PW, "permissions": ["websites"]})
st, m2 = owner.call("POST", f"/accounts/{A1}/team", {"name": "mail", "password": PW, "permissions": ["email"]})
for who, want in (("mt1.web", 202), ("mt1.mail", 403)):
    s = Session()
    s.login(who, PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("PUT", f"/domains/{primary}/maintenance", {"enabled": True, "title": "By " + who, "message": "", "retry_minutes": 0, "allow": ["198.51.100.0/24"]})
    check(st == want, f"{who} sets it: {want}", f"{st} {str(r)[:100]}")
    if st == 202:
        wait_job(r["job_id"])

# Another account's owner cannot.
st, o2 = api("POST", "/accounts", {"username": "mt2", "domain": "mt2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("mt2", PW)
st, r = other.call("PUT", f"/domains/{primary}/maintenance", {"enabled": False, "title": "", "message": "", "retry_minutes": 0, "allow": []})
check(st == 404, "another account's owner cannot touch it", f"{st}")
api("POST", f"/accounts/{o2['id']}/terminate", {"confirm": "mt2"})

# Off.
st, r = maintenance(enabled=False)
check(st == 202 and not r["maintenance"]["enabled"], "turned off", f"{st}")
ok, got = until(lambda: get(HOST)[0] == 200, "open")
check(ok and "hello-site" in get(HOST)[2], "the site is open again", str(got))
check(get(ALIAS)[0] == 200, "and its alias")
conf = subprocess.run(["apachectl", "-t"], capture_output=True, text=True)
check(conf.returncode == 0, "Apache's configuration is valid", conf.stderr[-200:])
st, ev = api("GET", "/audit?action=domain.maintenance&limit=10")
check(st == 200 and len(ev["items"]) >= 4, "the changes are in the audit log", f"{st} {len(ev.get('items', []))}")

clean()
finish()
