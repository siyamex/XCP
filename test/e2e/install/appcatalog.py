#!/usr/bin/env python3
"""End-to-end test of the app catalogue (USR-APP-01, ADR-0125), run as root on a server where XCP is installed and the network reaches the vendors:
every app but WordPress (installer.py) is installed by a customer into an empty folder of its domain, the site is fetched and must show its marker,
the files belong to the customer, no secret is left in the folder, and uninstalling empties the folder and drops the database. XCP_E2E_APPS=a,b runs
only those. A recipe is added to the catalogue only after it passes here."""
import os, pwd, subprocess, sys, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "catalog test password 1234"
ADMIN_PW = "appadminpass98765"
USER, DOMAIN = "cat1", "cat1.xcp.test"
HOME = f"/home/{USER}"

# recipe -> (inputs, the page to fetch, what it must show)
APPS = {
    "phpmyadmin": ({}, "/index.php", "phpMyAdmin"),
    "mediawiki": ({"wiki_name": "E2E Wiki", "admin_user": "Boss", "admin_password": ADMIN_PW}, "/index.php?title=Main_Page", "E2E Wiki"),
    "joomla": ({"site_name": "E2E Joomla", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "E2E Joomla"),
    "roundcube": ({}, "/", "Roundcube Webmail"),
    "grav": ({"site_title": "E2E Grav"}, "/", "__GRAV_CONFIG__"),  # a fresh Grav shows its first-run admin until the owner signs up
    "privatebin": ({"site_name": "E2E Bin"}, "/", "E2E Bin"),
    "dokuwiki": ({"wiki_title": "E2E Doku", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/doku.php?id=start", "E2E Doku"),
    "freshrss": ({"site_title": "E2E Feeds", "admin_user": "boss", "admin_password": ADMIN_PW}, "/p/", "E2E Feeds"),
    "kanboard": ({"admin_user": "boss", "admin_password": ADMIN_PW}, "/?controller=AuthController&action=login", 'name="csrf_token"'),
    "nextcloud": ({"admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/status.php", '"installed":true'),
    "yourls": ({"admin_user": "boss", "admin_password": ADMIN_PW}, "/admin/", 'name="username"'),
    "backdrop": ({"site_name": "E2E Backdrop", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "E2E Backdrop"),
    "opencart": ({"admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "Your Store"),
    "concretecms": ({"site_name": "E2E Concrete", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "E2E Concrete"),
    "drupal": ({"site_name": "E2E Drupal", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "E2E Drupal"),
    "dolibarr": ({"admin_user": "boss", "admin_password": ADMIN_PW}, "/", 'name="username"'),
    "mybb": ({"board_name": "E2E Forum", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}, "/", "E2E Forum"),
    "matomo": ({"admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com", "site_name": "E2E Site", "site_url": "https://example.com"}, "/index.php?module=Login", "form_nonce"),
}
only = [x for x in os.environ.get("XCP_E2E_APPS", "").split(",") if x]


def curl(path):
    r = subprocess.run(["curl", "-s", "-L", "-m", "60", "--resolve", f"{DOMAIN}:80:127.0.0.1", f"http://{DOMAIN}{path}"], capture_output=True, text=True)
    return r.stdout


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == USER:
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": USER, "domain": DOMAIN, "package_id": default, "password": PW})
wait_job(a["job_id"])
A = a["id"]
u = Session()
u.login(USER, PW)
st, ds = u.call("GET", f"/accounts/{A}/domains")
primary = next(d for d in ds["items"] if d["name"] == DOMAIN)
st, cat = u.call("GET", "/app-catalog")
have = {r["id"]: r for r in cat["items"]}
check(all(r.get("category") for r in cat["items"]), "every app has a category", str([r["id"] for r in cat["items"] if not r.get("category")]))

for rid, (inputs, probe, marker) in APPS.items():
    if only and rid not in only:
        continue
    if rid not in have:
        print(f"SKIP {rid}: not in the catalogue yet")
        continue
    st, inst = u.call("POST", f"/accounts/{A}/app-installs", {"recipe": rid, "domain_id": primary["id"], "inputs": inputs})
    check(st == 202, f"{rid}: the customer installs it", f"{st} {inst}")
    if st != 202:
        continue
    job = u.wait_job(inst["job_id"]) if False else None
    for _ in range(600):  # downloads and installs can take minutes
        st, job = u.call("GET", f"/jobs/{inst['job_id']}")
        if job and job["status"] in ("succeeded", "failed"):
            break
        time.sleep(1)
    check(job and job["status"] == "succeeded", f"{rid}: the install job succeeds", str(job.get("error") or job.get("result"))[:900] if job else "")
    if job and job["status"] == "succeeded":
        body = curl(probe)
        check(marker in body, f"{rid}: the site shows {marker!r}", body[:300].replace("\n", " "))
        uid = pwd.getpwnam(USER).pw_uid
        check(all(os.stat(os.path.join(HOME, "public_html", f)).st_uid == uid for f in os.listdir(f"{HOME}/public_html")), f"{rid}: the files belong to the customer", "")
        leaked = subprocess.run(["grep", "-rIl", "--exclude-dir=vendor", "-e", ADMIN_PW, f"{HOME}/public_html"], capture_output=True, text=True).stdout.split()
        check(not leaked, f"{rid}: the admin password is in no file of the folder", str(leaked[:3]))
        if rid == "dokuwiki":  # the administrator exists, with a hash and not the password
            users = open(f"{HOME}/public_html/conf/users.auth.php").read()
            check("boss:$2y$" in users and ADMIN_PW not in users and not os.path.exists(f"{HOME}/public_html/install.php"), "dokuwiki: the administrator has a bcrypt hash and install.php is gone", users[:120])
        st, items = u.call("GET", f"/accounts/{A}/app-installs")
        check(items["items"] and items["items"][0]["status"] == "ok", f"{rid}: listed as installed", str(items)[:200])
        if have[rid].get("admin_path"):
            got = items["items"][0].get("admin_url", "")
            check(got.endswith(have[rid]["admin_path"]), f"{rid}: the install links to its admin", got)
    st, r = u.call("DELETE", f"/app-installs/{inst['id']}")
    check(st == 202, f"{rid}: uninstall", f"{st} {r}")
    u.wait_job(r["job_id"])
    time.sleep(1)
    dbs = subprocess.run(["mariadb", "-N", "-e", "SHOW DATABASES LIKE '" + USER + "\\_%'"], capture_output=True, text=True).stdout.split()
    left = os.listdir(f"{HOME}/public_html")
    check(left == [] and dbs == [], f"{rid}: the folder is empty and the database is gone", f"{left[:5]} {dbs}")

st, t = api("POST", f"/accounts/{A}/terminate", {"confirm": USER})
wait_job(t["job_id"])
finish()
