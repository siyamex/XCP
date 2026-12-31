#!/usr/bin/env python3
"""End-to-end test of the provider's home page (ADR-0247) and of the panel without a port in its address (ADR-0260), run as root on a
server where XCP is installed: the server's name shows the panel, and at / the page once it is published, to who is not signed in;
phpMyAdmin and other names stay apart; nobody on the server can speak for a visitor; a hosted domain can show the page and gets its own
files back; no account can take the ports behind it; free names below the provider's domain are found and taken (ADR-0261)."""
import base64, http.client, json, os, ssl, socket, subprocess, time

from xcpe2e import admin, as_user, check, finish

s = admin()
api = s.call
HOST = subprocess.run(["sh", "-c", "grep -m1 -A1 'VirtualHost \\*:443' /etc/apache2/sites-available/xcp.conf /etc/httpd/conf.d/zz-xcp.conf 2>/dev/null | grep -o 'ServerName .*' | cut -d' ' -f2"], capture_output=True, text=True).stdout.strip()
insecure = ssl._create_unverified_context()


def get(host, path="/", tls=True, cookie="", port=443, **headers):
    c = http.client.HTTPSConnection("127.0.0.1", port, timeout=10, context=insecure) if tls else http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": host, **({"Cookie": cookie} if cookie else {}), **{k.replace("_", "-"): v for k, v in headers.items()}})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    c.close()
    return r.status, body, r


def quiet():
    for _ in range(120):
        if not any(api("GET", f"/server/jobs?status={x}")[1].get("items") for x in ("queued", "running")):
            return
        time.sleep(0.5)


def until(fn, tries=30):
    for _ in range(tries):
        if fn():
            return True
        time.sleep(0.5)
    return False


for a in api("GET", "/accounts")[1]["items"]:
    if a["username"] == "homec1":
        s.wait_job(api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "homec1"})[1]["job_id"])

st, b, r = get(HOST)
check(st == 200 and '<div id="root">' in b, "before a page is published the server's name shows the panel", f"{st} {b[:200]}")
st, b, r = get(HOST, "/api/v1/me")
check(st == 401 and "unauth" in b, "its API answers there", f"{st} {b[:200]}")
st, b, r = get(HOST, "/", port=2443, Host=f"{HOST}:2443", Sec_Fetch_Dest="document")
check(st == 302 and r.getheader("Location") == f"https://{HOST}/", "the address with the port leads to the one without", f"{st} {r.getheader('Location')}")
check(get("127.0.0.1:2443", "/", port=2443, Sec_Fetch_Dest="document")[0] == 200, "but by IP address the panel stays on its port")

# A sign-in through Apache is a visitor's: their address counts, not one they write themselves, and the session works for a change too.
jar = {}


def web(method, path, body=None, **headers):
    c = http.client.HTTPSConnection("127.0.0.1", 443, timeout=20, context=insecure)
    c.request(method, "/api/v1" + path, json.dumps(body) if body is not None else None,
              {"Host": HOST, "Origin": f"https://{HOST}", "Content-Type": "application/json", "Cookie": "; ".join(f"{k}={v}" for k, v in jar.items()), **headers})
    r = c.getresponse()
    for k, v in r.getheaders():
        if k.lower() == "set-cookie":
            jar.update([v.split(";")[0].split("=", 1)])
    raw = r.read()
    return r.status, json.loads(raw) if raw else {}


st, v = web("GET", "/auth/oidc")
check(st == 200, "a public page of the API", st)
for forged in ({"X-Forwarded-For": "203.0.113.99"}, {"X-Forwarded-For": "203.0.113.99", "X-Xcp-Front-Key": "guess"}):
    web("POST", "/auth/login", {"username": "nobody-here", "password": "wrong password 1"}, **forged)
time.sleep(1)
log = subprocess.run(["journalctl", "-u", "xcp-api", "-n", "40", "--no-pager", "-o", "cat"], capture_output=True, text=True).stdout
seen = [json.loads(x)["ip"] for x in log.splitlines() if x.startswith("{") and '"/api/v1/auth/login"' in x and '"http request"' in x][-2:]
check(len(seen) == 2 and "203.0.113.99" not in seen, "a visitor cannot choose the address the panel sees", f"{seen}")
c = http.client.HTTPConnection("127.0.0.1", 881, timeout=10)
c.request("GET", "/login", headers={"Host": HOST, "X-Forwarded-For": "203.0.113.99"})
check(c.getresponse().status == 403, "nobody else on the server can speak to the panel there")
r = subprocess.run(["runuser", "-u", "nobody", "--", "cat", "/etc/apache2/xcp/panel.conf", "/etc/xcp/secrets/front.key"], capture_output=True, text=True)
check(r.returncode != 0 and not r.stdout, "nor read the key", r.stdout)
raw = ssl._create_unverified_context().wrap_socket(socket.create_connection(("127.0.0.1", 443), timeout=10), server_hostname=HOST)
raw.sendall((f"GET /api/v1/server/terminal HTTP/1.1\r\nHost: {HOST}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nOrigin: https://{HOST}\r\n"
             f"Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: {base64.b64encode(os.urandom(16)).decode()}\r\n\r\n").encode())
first = raw.recv(200).decode(errors="replace").split("\r\n")[0]
check(" 401" in first or " 403" in first or " 404" in first, "a WebSocket request reaches the panel, which asks who it is", first)
raw.close()

pk = next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")
st, _ = api("PUT", f"/billing/prices/{pk['id']}", {"price_minor": 450, "currency": "usd", "for_sale": True, "blurb": "E2E plan", "cycle": "monthly"})
check(st == 200, "the package is on sale", st)
st, v = api("GET", "/site")
draft, before = v["draft"], json.dumps(v["draft"])
draft["title"] = "E2E Hosting"
draft["pages"] = [{"slug": "terms", "title": "Terms", "text": "## Be nice\n<script>alert(1)</script>", "menu": True, "hidden": False}]
st, _ = api("PUT", "/site", draft)
check(st == 200, "the draft is saved", st)
st, v = api("POST", "/site/publish")
check(st == 200 and v["enabled"] and not v["changed"], "and published", v)
st, b, r = get(HOST)
check(st == 200 and "E2E Hosting" in b and "$4.50" in b, "the server's name shows the page with the price", f"{st} {b[:200]}")
check('href="/login"' in b and 'href="/store?' in b, "with links to the panel")
check("script-src" not in (r.getheader("Content-Security-Policy") or "") and "default-src 'none'" in r.getheader("Content-Security-Policy", ""), "and no scripts allowed")
check(get(HOST, cookie="__Host-xcp_session=x")[0] == 200, "with a session cookie it is the panel")
st, b, _ = get(HOST, "/p/terms")
check(st == 200 and "<h2>Be nice</h2>" in b and "<script>" not in b, "a text page, with HTML escaped", st)
check(get(HOST, "/status")[0] == 200 and get(HOST, "/site-assets/base.css")[0] == 200 and get(HOST, "/login")[0] == 200, "status page, stylesheet and sign-in")
st, b, r = get(HOST, "/phpmyadmin/?x=1")
check(st == 302 and r.getheader("Location") == f"https://{HOST}:2096/phpmyadmin/?x=1", "phpMyAdmin has an origin of its own", f"{st} {r.getheader('Location')}")
check(get(HOST, "/phpmyadmin/", port=2096)[0] != 404 and get("unknown.example", "/phpmyadmin/", port=2096)[0] == 403, "and answers there, for the server's name")
check(get(HOST, "/webmail/")[2].getheader("Location") == f"https://{HOST}:2096/webmail/", "webmail too")
check("E2E Hosting" not in get("unknown.example")[1] and "E2E Hosting" not in get("unknown.example", tls=False)[1], "other names do not show it")

st, a = api("POST", "/accounts", {"username": "homec1", "domain": "homec1.xcp.test", "package_id": pk["id"], "password": "home page test password 1"})
s.wait_job(a["job_id"])
quiet()
as_user("homec1", "/home/homec1/public_html/index.html", "MY OWN SITE")
check("MY OWN SITE" in get("homec1.xcp.test", tls=False)[1], "a customer's site")
dom = api("GET", f"/accounts/{a['account']['id'] if 'account' in a else a['id']}/domains")[1]["items"][0]
st, v = api("PUT", "/site/options", {"enabled": True, "domain_id": dom["id"]})
check(st == 200 and v["domain"] == "homec1.xcp.test", "the domain is chosen", v)
quiet()
check(until(lambda: "E2E Hosting" in get("homec1.xcp.test", tls=False)[1]), "and shows the home page", get("homec1.xcp.test", tls=False)[1][:200])
check("E2E Hosting" in get("www.homec1.xcp.test", tls=False)[1], "with www too")
check(f"https://{HOST}/login" in get("homec1.xcp.test", tls=False)[1], "with links to the panel, without a port")
st, v = api("PUT", "/site/options", {"enabled": True, "domain_id": ""})
quiet()
check(until(lambda: "MY OWN SITE" in get("homec1.xcp.test", tls=False)[1]), "given back, it shows its own files")

r = subprocess.run(["runuser", "-u", "homec1", "--", "python3", "-c", "import socket; socket.socket().bind(('127.0.0.1', 881))"], capture_output=True)
check(r.returncode != 0, "an account cannot take a port below 1024")

st, v = api("PUT", "/server/offered-domains", {"domains": ["free.xcp.test"]})
check(st == 200 and v["items"][0]["name"] == "free.xcp.test" and v["addresses"], "a domain is offered", v)
st, b, _ = get(HOST, "/api/v1/store/subdomains?name=shop1")
check(st == 200 and json.loads(b)["items"] == [{"domain": "shop1.free.xcp.test", "available": True}], "a visitor finds a free name", b)
st, o = api("POST", "/store/orders", {"package_id": pk["id"], "email": "a@example.com", "username": "homec2", "domain": "www.free.xcp.test", "password": "home page test password 1"})
check(st == 409 and o["code"] == "subdomain_reserved", "a reserved name cannot be ordered", o)
acct = a["account"]["id"] if "account" in a else a["id"]
st, d = api("POST", f"/accounts/{acct}/domains", {"kind": "addon", "name": "shop1.free.xcp.test"})
check(st in (200, 201, 202), "a free name is added to an account", f"{st} {d}")
quiet()
check(json.loads(get(HOST, "/api/v1/store/subdomains?name=shop1")[1])["items"][0]["available"] is False, "and is taken from then on")
api("PUT", "/server/offered-domains", {"domains": []})
caps = subprocess.run("grep CapEff /proc/$(systemctl show -p MainPID --value xcp-api)/status", shell=True, capture_output=True, text=True).stdout.split()[-1]
check(int(caps, 16) == 1 << 10, "the panel has the one capability it needs", caps)

api("PUT", "/site", json.loads(before))
st, v = api("PUT", "/site/options", {"enabled": False, "domain_id": ""})
check('<div id="root">' in get(HOST)[1], "switched off, the name shows the panel again")
api("PUT", f"/billing/prices/{pk['id']}", {"price_minor": 0, "currency": "usd", "for_sale": False, "blurb": "", "cycle": "monthly"})
s.wait_job(api("POST", f"/accounts/{dom['account_id'] if 'account_id' in dom else a.get('id', a.get('account', {}).get('id'))}/terminate", {"confirm": "homec1"})[1]["job_id"])
finish()
