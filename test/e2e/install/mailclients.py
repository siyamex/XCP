#!/usr/bin/env python3
"""End-to-end test of mail client setup (USR-MAIL-12, ADR-0050), run as root
on a server where XCP is installed: Thunderbird's and Outlook's lookups on a
hosted domain's website, through Apache, return the server's settings;
unknown domains get nothing; a mailbox's Apple profile downloads for its
owner only."""
import http.client, urllib.error, urllib.request

from xcpe2e import API, Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mailclients test password 1234"
DOMAIN = "mc1.xcp.test"


def http_req(method, host, path, body=None):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=15)
    c.request(method, path, body=body, headers={"Host": host, "Content-Type": "text/xml"} if body else {"Host": host})
    r = c.getresponse()
    out = r.status, r.getheader("Content-Type") or "", r.read().decode(errors="replace")
    c.close()
    return out


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("mc1", "mc2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids = {}
for u in ("mc1", "mc2"):
    st, a = api("POST", "/accounts", {"username": u, "domain": f"{u}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    ids[u] = a["id"]
user = Session()
user.login("mc1", PW)
st, o = user.call("GET", f"/accounts/{ids['mc1']}/mail")
server = o["server"]
st, mb = user.call("POST", f"/accounts/{ids['mc1']}/mailboxes", {"domain_id": o["domains"][0]["id"], "local": "info", "password": PW})
user.wait_job(mb.get("job_id", ""))
st, lst = user.call("GET", f"/accounts/{ids['mc1']}/mail")
mid = next(m["id"] for m in lst["mailboxes"] if m["address"] == f"info@{DOMAIN}")

st, ctype, body = http_req("GET", DOMAIN, f"/.well-known/autoconfig/mail/config-v1.1.xml?emailaddress=info%40{DOMAIN}")
check(st == 200 and "xml" in ctype and f"<domain>{DOMAIN}</domain>" in body and f"<hostname>{server}</hostname>" in body and "<port>993</port>" in body,
      "Thunderbird's lookup on the domain's site gets the settings", f"{st} {body[:300]}")
st, ctype, body = http_req("GET", "autoconfig." + DOMAIN, "/mail/config-v1.1.xml")
check(st == 200 and f"<domain>{DOMAIN}</domain>" in body, "and on autoconfig.<domain>", f"{st} {body[:200]}")
req = f'<?xml version="1.0"?><Autodiscover xmlns="http://schemas.microsoft.com/exchange/autodiscover/outlook/requestschema/2006"><Request><EMailAddress>info@{DOMAIN}</EMailAddress><AcceptableResponseSchema>http://schemas.microsoft.com/exchange/autodiscover/outlook/responseschema/2006a</AcceptableResponseSchema></Request></Autodiscover>'
st, ctype, body = http_req("POST", DOMAIN, "/Autodiscover/Autodiscover.xml", req)
check(st == 200 and f"<LoginName>info@{DOMAIN}</LoginName>" in body and f"<Server>{server}</Server>" in body, "Outlook's lookup gets the settings", f"{st} {body[:300]}")
st, ctype, body = http_req("GET", "unknown.example", "/.well-known/autoconfig/mail/config-v1.1.xml?emailaddress=a%40unknown.example")
check(st == 404, "a domain this server does not have gets nothing", f"{st}")
st, ctype, body = http_req("GET", DOMAIN, "/")
check(st in (200, 403), "the site itself still answers", f"{st}")

req = urllib.request.Request(API + f"/mailboxes/{mid}/profile")
with user.opener.open(req) as r:
    prof, disp = r.read().decode(), r.headers.get("Content-Disposition", "")
check(f"<string>info@{DOMAIN}</string>" in prof and "com.apple.mail.managed" in prof and "mobileconfig" in disp, "the Apple profile downloads", disp)
other = Session()
other.login("mc2", PW)
try:
    with other.opener.open(urllib.request.Request(API + f"/mailboxes/{mid}/profile")) as r:
        st = r.status
except urllib.error.HTTPError as e:
    st = e.code
check(st in (403, 404), "another customer cannot download it", f"{st}")

clean()
finish()
