#!/usr/bin/env python3
"""End-to-end test of the app installer (USR-APP-01, ADR-0060), run as root
on a server where XCP is installed: a customer installs WordPress from the
catalogue into their domain; the pinned archive is downloaded and unpacked as
the customer, the database is made, the site answers and its admin can log
in; no password shows in the job; a folder in use or not empty is refused;
updating works; another customer cannot touch it; uninstalling empties the
folder and drops the database."""
import os, pwd, sqlite3, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "installer test password 1234"
ADMIN_PW = "wp admin pass 98765"
USER, DOMAIN = "inst1", "inst1.xcp.test"
HOME = f"/home/{USER}"


def curl(*args):
    r = subprocess.run(["curl", "-s", "-m", "30", "--resolve", f"{DOMAIN}:80:127.0.0.1", *args], capture_output=True, text=True)
    return r.stdout


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("inst1", "inst2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("inst1", "inst2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login(USER, PW)
u2.login("inst2", PW)
A1 = accts[USER]

st, cat = u1.call("GET", "/app-catalog")
wp = next((r for r in cat["items"] if r["id"] == "wordpress"), None)
check(st == 200 and wp and wp["version"] == "7.1.5" and any(i["secret"] for i in wp["inputs"]), "the catalogue has WordPress 7.1.5", str(cat)[:300])
st, ds = u1.call("GET", f"/accounts/{A1}/domains")
primary = next(d for d in ds["items"] if d["name"] == DOMAIN)

inputs = {"title": "E2E Blog", "admin_user": "boss", "admin_password": ADMIN_PW, "admin_email": "boss@example.com"}
st, inst = u1.call("POST", f"/accounts/{A1}/app-installs", {"recipe": "wordpress", "domain_id": primary["id"], "inputs": inputs})
check(st == 202 and inst["folder"] == "public_html" and inst["database"].startswith("inst1_wo"), "the customer installs WordPress", f"{st} {inst}")
db = sqlite3.connect("/var/lib/xcp/xcp.db")
payloads = " ".join(r[0] for r in db.execute("SELECT CAST(payload AS TEXT) FROM jobs WHERE id = ?", (inst["job_id"],)))
db.close()
check(ADMIN_PW not in payloads and "wp admin pass" not in payloads, "the job does not hold the admin password in the clear")
job = u1.wait_job(inst["job_id"])
check(job["status"] == "succeeded", "the install job succeeds", str(job.get("error") or job.get("result"))[:600])
check(ADMIN_PW not in str(job) and "wp admin pass" not in str(job), "nor does its result (WP-CLI prints prompted values back)", "")

uid = pwd.getpwnam(USER).pw_uid
check(os.stat(f"{HOME}/public_html/wp-config.php").st_uid == uid and os.stat(f"{HOME}/public_html/wp-includes").st_uid == uid, "the files belong to the customer")
check(not os.path.exists(f"{HOME}/public_html/index.html"), "the placeholder page is gone")
check(os.path.exists("/var/cache/xcp/recipes/053857d980eaee8702c617c685948becb9be2523ba0dcbc98e4dbb2300367c79.tar.gz"), "the checked archive is cached by its SHA-256")
home = curl(f"http://{DOMAIN}/")
check("E2E Blog" in home, "the site answers with its title", home[:300])
jar = "/tmp/installer-e2e.jar"
curl("-c", jar, "-b", "wordpress_test_cookie=WP%20Cookie%20check", "-o", "/dev/null", f"http://{DOMAIN}/wp-login.php")
headers = curl("-i", "-b", jar, "-b", "wordpress_test_cookie=WP%20Cookie%20check", "--data-urlencode", "log=boss",
               "--data-urlencode", f"pwd={ADMIN_PW}", "--data-urlencode", "testcookie=1", f"http://{DOMAIN}/wp-login.php")
check("wp-admin" in headers.split("\r\n\r\n")[0] and "wordpress_logged_in" in headers, "the admin logs in with the chosen password", headers[:500])
dbs = subprocess.run(["mariadb", "-N", "-e", f"SHOW DATABASES LIKE 'inst1\\_wo%'"], capture_output=True, text=True).stdout.split()
check(dbs == [inst["database"]], "its database exists", str(dbs))

st, items = u1.call("GET", f"/accounts/{A1}/app-installs")
it = items["items"][0]
check(it["status"] == "ok" and it["version"] == "7.1.5" and it["url"] == f"http://{DOMAIN}", "the install is listed with its version", str(it))

# A folder in use, or not empty, is refused.
st, r = u1.call("POST", f"/accounts/{A1}/app-installs", {"recipe": "wordpress", "domain_id": primary["id"], "path": "blog", "inputs": inputs})
check(st == 409, "not inside another app's folder", f"{st} {r}")
st, sub = u1.call("POST", f"/accounts/{A1}/domains", {"kind": "sub", "name": "full", "parent_id": primary["id"]})
u1.wait_job(sub["job_id"])
st, subd = u1.call("GET", f"/accounts/{A1}/domains")
full = next(d for d in subd["items"] if d["name"] == "full." + DOMAIN)
os.makedirs(f"{HOME}/{full['docroot']}", exist_ok=True)
with open(f"{HOME}/{full['docroot']}/mine.txt", "w") as f:
    f.write("keep me")
st, r = u1.call("POST", f"/accounts/{A1}/app-installs", {"recipe": "wordpress", "domain_id": full["id"], "inputs": inputs})
job = u1.wait_job(r["job_id"])
check(job["status"] == "failed" and "not empty" in (job.get("error") or ""), "a folder that is not empty is refused", str(job.get("error")))
check(open(f"{HOME}/{full['docroot']}/mine.txt").read() == "keep me", "and its files are untouched")
st, r2 = u1.call("DELETE", f"/app-installs/{r['id']}")
u1.wait_job(r2["job_id"])
check(open(f"{HOME}/{full['docroot']}/mine.txt").read() == "keep me", "uninstalling the failed install leaves the folder's own files")

# Update, and others.
st, r = u1.call("POST", f"/app-installs/{inst['id']}/update")
job = u1.wait_job(r["job_id"])
check(job["status"] == "succeeded", "updating runs WordPress's updater", str(job.get("error") or job.get("result"))[:400])
st, r = u2.call("DELETE", f"/app-installs/{inst['id']}")
check(st in (403, 404), "another customer cannot uninstall it", str(st))

# A copy on a subdomain (ADR-0180): its own database and address; the original keeps its own.
st, sub = u1.call("POST", f"/accounts/{A1}/domains", {"kind": "sub", "name": "copy", "parent_id": primary["id"]})
u1.wait_job(sub["job_id"])
st, subd = u1.call("GET", f"/accounts/{A1}/domains")
cp = next(d for d in subd["items"] if d["name"] == "copy." + DOMAIN)
st, c = u1.call("POST", f"/app-installs/{inst['id']}/clone", {"domain_id": cp["id"]})
check(st == 202 and c["database"] != inst["database"], "the customer copies the site to a subdomain", f"{st} {c}")
job = u1.wait_job(c["job_id"])
check(job["status"] == "succeeded", "the copy is made", str(job.get("error") or job.get("result"))[:600])
copy_home = subprocess.run(["curl", "-s", "-m", "30", "--resolve", f"copy.{DOMAIN}:80:127.0.0.1", f"http://copy.{DOMAIN}/"], capture_output=True, text=True).stdout
check("E2E Blog" in copy_home and f"copy.{DOMAIN}" in copy_home, "the copy answers with the title and its own address", copy_home[:300])
check(f"copy.{DOMAIN}" not in curl(f"http://{DOMAIN}/"), "the original keeps its address")

# Pushed back to the original (ADR-0251): first the files alone, then the database too.
def wp(folder, *args):
    return subprocess.run(["runuser", "-u", "inst1", "--", "wp", f"--path={HOME}/{folder}", *args], capture_output=True, text=True, cwd="/").stdout.strip()


os.makedirs(f"{HOME}/public_html/wp-content/uploads", exist_ok=True)
with open(f"{HOME}/public_html/wp-content/uploads/only-live.txt", "w") as f:
    f.write("live")
with open(f"{HOME}/{c['folder']}/from-copy.txt", "w") as f:
    f.write("copy")
wp(c["folder"], "option", "update", "blogname", "Pushed Blog")
st, items = u1.call("GET", f"/accounts/{A1}/app-installs")
check([i.get("push_to") for i in items["items"] if i["id"] == c["id"]] == [f"http://{DOMAIN}"], "the copy knows its original", str(items)[:400])
check(u1.call("POST", f"/app-installs/{inst['id']}/push", {})[0] == 409, "an original cannot be pushed")
check(u2.call("POST", f"/app-installs/{c['id']}/push", {})[0] in (403, 404), "another customer cannot push it")
st, r = u1.call("POST", f"/app-installs/{c['id']}/push", {})
job = u1.wait_job(r["job_id"])
page = curl(f"http://{DOMAIN}/")
check(job["status"] == "succeeded" and curl(f"http://{DOMAIN}/from-copy.txt") == "copy" and "E2E Blog" in page and "Pushed Blog" not in page,
      "the files go live, the content does not", str(job.get("error"))[:400])
st, r = u1.call("POST", f"/app-installs/{c['id']}/push", {"database": True, "backup": True})
job = u1.wait_job(r["job_id"])
page = curl(f"http://{DOMAIN}/")
check(job["status"] == "succeeded" and "Pushed Blog" in page and f"copy.{DOMAIN}" not in page, "with the database the content goes live at its own address", str(job.get("error"))[:400] + page[:200])
check(os.path.exists(f"{HOME}/public_html/wp-content/uploads/only-live.txt"), "what only the original had stays")
st, r = u1.call("DELETE", f"/app-installs/{c['id']}")
u1.wait_job(r["job_id"])

# Uninstall.
st, r = u1.call("DELETE", f"/app-installs/{inst['id']}")
check(st == 202, "uninstall", f"{st} {r}")
u1.wait_job(r["job_id"])
for _ in range(40):
    dbs = subprocess.run(["mariadb", "-N", "-e", f"SHOW DATABASES LIKE 'inst1\\_wo%'"], capture_output=True, text=True).stdout.split()
    if not dbs:
        break
    time.sleep(0.5)
check(os.listdir(f"{HOME}/public_html") == [] and dbs == [], "the folder is empty and the database is gone", f"{os.listdir(HOME + '/public_html')[:5]} {dbs}")
st, items = u1.call("GET", f"/accounts/{A1}/app-installs")
check(items["items"] == [], "nothing is listed", str(items))

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
finish()
