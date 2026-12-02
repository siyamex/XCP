#!/usr/bin/env python3
"""End-to-end test of the web application firewall (ADM-SEC-04, USR-WEB-10,
ADR-0064), run as root on a server where XCP is installed: ModSecurity and
the OWASP CRS are installed and off; a domain set to on answers an SQL
injection with 403 and plain requests normally; the log shows the request
and its rules to the customer, not to another; switching those rules off
lets it through; detect logs without blocking; the server's default reaches
domains that follow it."""
import os, pwd, subprocess, time, urllib.parse

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "waf test password 1234"
DOMAIN = "waf1.xcp.test"
ATTACK = "/?id=" + urllib.parse.quote("1' OR '1'='1' UNION SELECT password FROM users --")


def get(path="/"):
    r = subprocess.run(["curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "-m", "15", "-A", "Mozilla/5.0 xcp-e2e",
                        "--resolve", f"{DOMAIN}:80:127.0.0.1", f"http://{DOMAIN}{path}"], capture_output=True, text=True)
    return r.stdout


def vhost():
    return "".join(open(p).read() for p in __import__("glob").glob("/etc/apache2/xcp/vhosts/waf1*.conf"))


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("waf1", "waf2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("waf1", "waf2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
A1 = accts["waf1"]
home = "/home/waf1/public_html"
with open(f"{home}/index.php", "w") as f:
    f.write("<?php echo 'ok';")
pw = pwd.getpwnam("waf1")
os.chown(f"{home}/index.php", pw.pw_uid, pw.pw_gid)
for n in ("index.html",):
    if os.path.exists(f"{home}/{n}"):
        os.remove(f"{home}/{n}")
api("PUT", "/server/settings", {"values": {"web.waf_default": "off"}})

st, o = api("GET", f"/accounts/{A1}/waf")
check(st == 200 and o["installed"] and o["crs_version"].startswith("3.") and o["default"] == "off", "ModSecurity and the CRS are installed, off by default", str(o))
dom = next(d for d in o["domains"] if d["name"] == DOMAIN)
check(get(ATTACK) == "200", "off: an attack is not looked at", get(ATTACK))

st, r = api("PUT", f"/domains/{dom['domain_id']}/waf", {"mode": "on"})
wait_job(r["job_id"])
check("SecRuleEngine On" in vhost(), "on: the vhost turns the engine on")
check(get("/") == "200" and get(ATTACK) == "403", "a plain request passes, an SQL injection gets 403", f"{get('/')} {get(ATTACK)}")

u1, u2 = Session(), Session()
u1.login("waf1", PW)
u2.login("waf2", PW)
entry = None
for _ in range(20):
    st, log = u1.call("GET", f"/accounts/{A1}/waf/log?limit=20")
    entry = next((e for e in log.get("items", []) if e["host"] == DOMAIN and e["status"] == 403), None)
    if entry:
        break
    time.sleep(0.5)
check(entry is not None and any(r["id"].startswith("942") for r in entry["rules"]), "the customer sees the request and the SQL injection rules", str(entry)[:400])
st, r = u2.call("GET", f"/accounts/{A1}/waf/log")
check(st in (403, 404), "another customer cannot read it", str(st))
st, r = u1.call("PUT", f"/domains/{dom['domain_id']}/waf", {"mode": "off"})
check(st in (202, 403), "a customer changes it only with the feature", str(st))

ids = sorted({int(r["id"]) for r in (entry or {}).get("rules", [])})
st, r = api("PUT", f"/domains/{dom['domain_id']}/waf", {"mode": "on", "disabled": ids})
wait_job(r["job_id"])
check(all(f"SecRuleRemoveById {i}" in vhost() for i in ids) and get(ATTACK) == "200", "switching off the rules that fired lets it through", get(ATTACK))

st, r = api("PUT", f"/domains/{dom['domain_id']}/waf", {"mode": "detect"})
wait_job(r["job_id"])
before = len(api("GET", f"/accounts/{A1}/waf/log?limit=500")[1]["items"])
code = get(ATTACK + "&again=1")
time.sleep(1)
after = len(api("GET", f"/accounts/{A1}/waf/log?limit=500")[1]["items"])
check(code == "200" and "SecRuleEngine DetectionOnly" in vhost() and after > before, "detect logs the attack without blocking", f"{code} {before} {after}")

# Following the server's default.
st, r = api("PUT", f"/domains/{dom['domain_id']}/waf", {"mode": ""})
wait_job(r["job_id"])
st, r = api("PUT", "/server/settings", {"values": {"web.waf_default": "on"}})
check(st == 200, "the admin sets the default to on", f"{st} {r}")
for _ in range(60):
    if get(ATTACK) == "403":
        break
    time.sleep(1)
check(get(ATTACK) == "403", "a domain that follows the default is protected", get(ATTACK))
st, r = api("GET", "/server/waf/log?limit=5")
check(st == 200 and r["items"], "the admin reads every site's log")
api("PUT", "/server/settings", {"values": {"web.waf_default": "off"}})
for _ in range(60):
    if get(ATTACK) == "200":
        break
    time.sleep(1)
check(get(ATTACK) == "200", "back to off")

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
finish()
