#!/usr/bin/env python3
"""End-to-end test of the WordPress manager (USR-APP-02, ADR-0061), run as
root on a server where XCP is installed: sites are found however they were
installed; maintenance mode, debug log, hardening, automatic updates, a new
admin password, search and replace, updates and checks work on a real
WordPress; another customer cannot act on it; a folder that is not WordPress
is refused; no password shows in the jobs."""
import os, pwd, shutil, sqlite3, subprocess

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "wp manager test password 1234"
ADMIN_PW = "first admin pass 12345"
NEW_PW = "second admin pass 67890"
USER, DOMAIN = "wpm1", "wpm1.xcp.test"
HOME = f"/home/{USER}"


def curl(*args, host=DOMAIN):
    r = subprocess.run(["curl", "-s", "-m", "30", "--resolve", f"{host}:80:127.0.0.1", *args], capture_output=True, text=True)
    return r.stdout


def login(password):
    jar = "/tmp/wpm-e2e.jar"
    if os.path.exists(jar):
        os.remove(jar)
    curl("-c", jar, "-o", "/dev/null", f"http://{DOMAIN}/wp-login.php")
    h = curl("-i", "-b", jar, "-b", "wordpress_test_cookie=WP%20Cookie%20check", "--data-urlencode", "log=boss",
             "--data-urlencode", f"pwd={password}", "--data-urlencode", "testcookie=1", f"http://{DOMAIN}/wp-login.php")
    return "wordpress_logged_in" in h


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("wpm1", "wpm2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("wpm1", "wpm2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login(USER, PW)
u2.login("wpm2", PW)
A1 = accts[USER]
st, ds = u1.call("GET", f"/accounts/{A1}/domains")
primary = next(d for d in ds["items"] if d["name"] == DOMAIN)
st, inst = u1.call("POST", f"/accounts/{A1}/app-installs", {"recipe": "wordpress", "domain_id": primary["id"],
                   "inputs": {"title": "Manager Blog", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}})
job = u1.wait_job(inst["job_id"])
check(job["status"] == "succeeded", "WordPress is installed for the test", str(job.get("error"))[:300])
codes = [curl("-o", "/dev/null", "-w", "%{http_code}", f"http://{DOMAIN}{p}") for p in ("/hello-world/", "/wp-json/", "/no-such-page/")]
check(codes == ["200", "200", "404"], "readable links and /wp-json/ work (ADR-0256)", str(codes))

# A copy put there by hand is found too.
shutil.copytree(f"{HOME}/public_html", f"{HOME}/manual/site", symlinks=True)
pw = pwd.getpwnam(USER)
for root, dirs, files in os.walk(f"{HOME}/manual"):
    for n in [root] + [os.path.join(root, x) for x in dirs + files]:
        os.lchown(n, pw.pw_uid, pw.pw_gid)
st, sites = u1.call("GET", f"/accounts/{A1}/wordpress")
folders = {s["folder"]: s for s in sites["items"]}
check(st == 200 and folders.get("public_html", {}).get("installed") and folders["public_html"]["domain"] == DOMAIN
      and folders["public_html"]["version"] == "7.1.5" and "manual/site" in folders and not folders["manual/site"]["installed"],
      "both sites are found, the installer's marked", str(sites))


def act(action, params=None, password=None):
    body = {"folder": "public_html", "action": action}
    if params:
        body["params"] = params
    if password:
        body["password"] = password
    st, r = u1.call("POST", f"/accounts/{A1}/wordpress/actions", body)
    if st != 202:
        return {"status": st, "error": str(r)}
    return u1.wait_job(r["job_id"])


st, d = u1.call("GET", f"/accounts/{A1}/wordpress/details?folder=public_html")
check(st == 200 and d["url"] == f"http://{DOMAIN}" and not d["maintenance"] and not d["debug"], "the details are read", str(d))

j = act("maintenance-on")
page = curl(f"http://{DOMAIN}/")
check(j["status"] == "succeeded" and "maintenance" in page.lower(), "maintenance mode shows the notice", page[:200])
j = act("maintenance-off")
check(j["status"] == "succeeded" and "Manager Blog" in curl(f"http://{DOMAIN}/"), "and off again")

j = act("debug-on")
cfg = open(f"{HOME}/public_html/wp-config.php").read()
check(j["status"] == "succeeded" and "'WP_DEBUG', true" in cfg and "'WP_DEBUG_DISPLAY', false" in cfg, "debug logging goes on, not shown", cfg[-400:])
j = act("harden-on")
check(j["status"] == "succeeded" and "'DISALLOW_FILE_EDIT', true" in open(f"{HOME}/public_html/wp-config.php").read(), "the code editor is blocked")
j = act("auto-core", ["true"])
check(j["status"] == "succeeded", "core auto-updates set", str(j.get("error")))
j = act("auto-plugins", ["on"])
check(j["status"] == "succeeded", "plugin auto-updates on", str(j.get("error")))
st, d = u1.call("GET", f"/accounts/{A1}/wordpress/details?folder=public_html")
check(d["debug"] and d["file_edit_blocked"] and d["auto_core"] == "true", "the details show the changes", str(d))

check(login(ADMIN_PW), "the admin logs in with the first password")
j = act("reset-password", ["boss"], NEW_PW)
check(j["status"] == "succeeded" and login(NEW_PW) and not login(ADMIN_PW), "a new admin password works and the old does not", str(j.get("error")))
db = sqlite3.connect("/var/lib/xcp/xcp.db")
leak = db.execute("SELECT COUNT(*) FROM jobs WHERE CAST(payload AS TEXT) LIKE ?", (f"%{NEW_PW}%",)).fetchone()[0]
db.close()
check(leak == 0, "no job holds the password in the clear")

j = act("search-replace", [f"http://{DOMAIN}", f"http://www.{DOMAIN}"])
st, d = u1.call("GET", f"/accounts/{A1}/wordpress/details?folder=public_html")
check(j["status"] == "succeeded" and d["url"] == f"http://www.{DOMAIN}", "search and replace moves the address", f"{j.get('error')} {d}")
act("search-replace", [f"http://www.{DOMAIN}", f"http://{DOMAIN}"])

for action in ("core-update", "plugins-update", "themes-update", "verify", "cache-flush"):
    j = act(action)
    check(j["status"] == "succeeded", f"{action} runs", str(j.get("error"))[:300])

# Refusals.
st, r = u1.call("POST", f"/accounts/{A1}/wordpress/actions", {"folder": "mail", "action": "maintenance-on"})
check(st == 400, "a folder that is not WordPress is refused", f"{st} {r}")
st, r = u1.call("POST", f"/accounts/{A1}/wordpress/actions", {"folder": "public_html", "action": "search-replace", "params": ["--require=/tmp/x.php", "http://a.example"]})
check(st == 400, "an option in place of an address is refused", f"{st} {r}")
st, r = u2.call("POST", f"/accounts/{A1}/wordpress/actions", {"folder": "public_html", "action": "maintenance-on"})
check(st in (403, 404), "another customer cannot act on it", str(st))
st, r = u2.call("GET", f"/accounts/{A1}/wordpress")
check(st in (403, 404), "nor list it", str(st))

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
finish()
