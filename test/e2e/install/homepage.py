#!/usr/bin/env python3
"""End-to-end test of the provider's home page (ADR-0247), run as root on a server where XCP is installed: the server's name leads to
the panel until a page is published, then shows it over HTTPS with prices and links to the panel; phpMyAdmin and other names are not
touched; a hosted domain can show it and gets its own files back; no account can take the port behind it."""
import http.client, json, ssl, socket, subprocess, time

from xcpe2e import admin, as_user, check, finish

s = admin()
api = s.call
HOST = subprocess.run(["sh", "-c", "grep -m1 -A1 'VirtualHost \\*:443' /etc/apache2/sites-available/xcp.conf /etc/httpd/conf.d/zz-xcp.conf 2>/dev/null | grep -o 'ServerName .*' | cut -d' ' -f2"], capture_output=True, text=True).stdout.strip()
insecure = ssl._create_unverified_context()


def get(host, path="/", tls=True, cookie=""):
    c = http.client.HTTPSConnection("127.0.0.1", 443, timeout=10, context=insecure) if tls else http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": host, **({"Cookie": cookie} if cookie else {})})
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
check(st == 302 and r.getheader("Location") == f"https://{HOST}:2443/", "before a page is published the server's name leads to the panel", f"{st} {r.getheader('Location')}")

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
check(f'href="https://{HOST}:2443/login"' in b and f"https://{HOST}:2443/store?" in b, "with links to the panel")
check("script-src" not in (r.getheader("Content-Security-Policy") or "") and "default-src 'none'" in r.getheader("Content-Security-Policy", ""), "and no scripts allowed")
check(get(HOST, cookie="__Host-xcp_session=x")[0] == 200, "a panel cookie does not matter")
st, b, _ = get(HOST, "/p/terms")
check(st == 200 and "<h2>Be nice</h2>" in b and "<script>" not in b, "a text page, with HTML escaped", st)
check(get(HOST, "/status")[0] == 200 and get(HOST, "/site-assets/base.css")[0] == 200 and get(HOST, "/nothing")[0] == 404, "status page, stylesheet and a 404")
st, b, _ = get(HOST, "/phpmyadmin/")
check(st != 404 and "E2E Hosting" not in b, "phpMyAdmin is where it was", st)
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
st, v = api("PUT", "/site/options", {"enabled": True, "domain_id": ""})
quiet()
check(until(lambda: "MY OWN SITE" in get("homec1.xcp.test", tls=False)[1]), "given back, it shows its own files")

r = subprocess.run(["runuser", "-u", "homec1", "--", "python3", "-c", "import socket; socket.socket().bind(('127.0.0.1', 881))"], capture_output=True)
check(r.returncode != 0, "an account cannot take a port below 1024")
caps = subprocess.run("grep CapEff /proc/$(systemctl show -p MainPID --value xcp-api)/status", shell=True, capture_output=True, text=True).stdout.split()[-1]
check(int(caps, 16) == 1 << 10, "the panel has the one capability it needs", caps)

api("PUT", "/site", json.loads(before))
st, v = api("PUT", "/site/options", {"enabled": False, "domain_id": ""})
check(get(HOST)[0] == 302, "switched off, the name leads to the panel again")
api("PUT", f"/billing/prices/{pk['id']}", {"price_minor": 0, "currency": "usd", "for_sale": False, "blurb": "", "cycle": "monthly"})
s.wait_job(api("POST", f"/accounts/{dom['account_id'] if 'account_id' in dom else a.get('id', a.get('account', {}).get('id'))}/terminate", {"confirm": "homec1"})[1]["job_id"])
finish()
