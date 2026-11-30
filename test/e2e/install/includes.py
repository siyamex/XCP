#!/usr/bin/env python3
"""End-to-end test of the admin's custom Apache directives (ADM-WEB-03),
run as root on a server where XCP is installed: global, account and domain
directives reach a site in that order, directives Apache refuses are not
saved and change nothing, a <VirtualHost> section and customers are refused,
and everything is removed at the end."""
import http.client, os, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "includes test password 1234"
GLOBAL = "/etc/apache2/xcp/include.conf"


def headers(host):
    for _ in range(20):
        c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
        c.request("GET", "/", headers={"Host": host})
        r = c.getresponse()
        r.read()
        c.close()
        if r.status == 200:
            return {k.lower(): v for k, v in r.getheaders()}
        time.sleep(0.5)
    return {}


def apache_ok():
    return subprocess.run(["apachectl", "-t"], capture_output=True).returncode == 0


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "inc1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "inc1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, acct = api("POST", "/accounts", {"username": "inc1", "domain": "inc1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(acct["job_id"])
st, doms = api("GET", f"/accounts/{acct['id']}/domains")
dom = doms["items"][0]

# Global.
st, r = api("PUT", "/server/web/include", {"content": 'Header set X-Inc-Global "server"\nHeader set X-Inc-Order "global"'})
check(st == 200, "the admin sets global directives", f"{st} {r}")
check(os.path.exists(GLOBAL) and "X-Inc-Global" in open(GLOBAL).read(), "include.conf has them")
h = headers("inc1.xcp.test")
check(h.get("x-inc-global") == "server" and h.get("x-inc-order") == "global", "the site sends the global header", str(h))
st, r = api("PUT", "/server/web/include", {"content": "Bogus on"})
check(st == 409 and r.get("code") == "check_failed", "directives Apache refuses are not taken", f"{st} {r}")
check("X-Inc-Global" in open(GLOBAL).read() and apache_ok(), "the old file is kept and Apache is fine")
st, r = api("GET", "/server/web/include")
check(r["content"].startswith("Header set X-Inc-Global"), "and the saved directives too", str(r))

# Account and domain: later ones win.
st, r = api("PUT", f"/accounts/{acct['id']}/web-include", {"content": 'Header set X-Inc-Account "acct"\nHeader set X-Inc-Order "account"'})
check(st == 200 and r.get("job_id"), "the admin sets the account's directives", f"{st} {r}")
wait_job(r["job_id"])
st, r = api("PUT", f"/domains/{dom['id']}/web-include", {"content": 'Header set X-Inc-Order "domain"'})
check(st == 200, "and the domain's", f"{st} {r}")
wait_job(r["job_id"])
h = headers("inc1.xcp.test")
check(h.get("x-inc-global") == "server" and h.get("x-inc-account") == "acct" and h.get("x-inc-order") == "domain", "all three apply, the domain's last", str(h))
vhost = open("/etc/apache2/xcp/vhosts/inc1.conf").read() if os.path.exists("/etc/apache2/xcp/vhosts/inc1.conf") else ""
check("# Custom directives (ADM-WEB-03)" in vhost, "the vhost holds them", vhost[-600:])

st, r = api("PUT", f"/accounts/{acct['id']}/web-include", {"content": "Bogus on"})
check(st == 409 and "Bogus" in r.get("detail", "") + r.get("message", "") + str(r), "a refused account directive shows Apache's message", f"{st} {r}")
st, r = api("GET", f"/accounts/{acct['id']}/web-include")
check(r["content"].startswith("Header set X-Inc-Account"), "and is not saved", str(r))
check(headers("inc1.xcp.test").get("x-inc-account") == "acct" and apache_ok(), "the site is unchanged")
st, r = api("PUT", f"/domains/{dom['id']}/web-include", {"content": "</VirtualHost>\n<VirtualHost *:80>"})
check(st == 400, "a <VirtualHost> section is refused", f"{st} {r}")
user = Session()
user.login("inc1", PW)
st, _ = user.call("PUT", f"/domains/{dom['id']}/web-include", {"content": "Header set A b"})
check(st == 403, "customers cannot set them", f"{st}")
st, _ = user.call("GET", "/server/web/include")
check(st == 403, "or read them", f"{st}")

# Removed.
st, r = api("PUT", f"/domains/{dom['id']}/web-include", {"content": ""})
wait_job(r["job_id"])
st, r = api("PUT", f"/accounts/{acct['id']}/web-include", {"content": ""})
wait_job(r["job_id"])
st, r = api("PUT", "/server/web/include", {"content": ""})
check(st == 200 and not os.path.exists(GLOBAL), "the global file is removed")
h = headers("inc1.xcp.test")
check(not any(k.startswith("x-inc-") for k in h), "the site sends none of them", str(h))
st, r = api("GET", "/audit?action=web.include&limit=10")
check(len(r["items"]) >= 4, "the changes are audited", str(r)[:200])

st, t = api("POST", f"/accounts/{acct['id']}/terminate", {"confirm": "inc1"})
wait_job(t["job_id"])
finish()
