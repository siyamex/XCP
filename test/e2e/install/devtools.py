#!/usr/bin/env python3
"""End-to-end test of Composer and WP-CLI (USR-APP-07), run as root on a
server where XCP is installed: both are installed (WP-CLI checked against
its published SHA-512), and a customer with the apps feature runs them from
the panel as their own user in a folder of their home; bad folders and
customers without the feature are refused."""
import os, pwd, subprocess

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "devtools test password 1234"

check(os.path.exists("/usr/bin/composer"), "Composer is installed")
check(os.path.exists("/usr/local/bin/wp") and os.stat("/usr/local/bin/wp").st_mode & 0o755 == 0o755, "WP-CLI is installed")
check(open("/usr/local/share/xcp/wp-cli.version").read().strip() == "2.12.0", "the pinned WP-CLI release")

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("dev1", "dev2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, fls = api("GET", "/feature-lists")
base = fls["items"][0]
ids = {}
for name, apps in (("Devtools with apps", True), ("Devtools without", False)):
    found = next((x for x in fls["items"] if x["name"] == name), None)
    feats = [f for f in base["features"] if f != "apps"] + (["apps"] if apps else [])
    st, fl = api("PUT", f"/feature-lists/{found['id']}", {"name": name, "features": feats}) if found else api("POST", "/feature-lists", {"name": name, "features": feats})
    ids[name] = fl["id"]
st, pk = api("GET", "/packages")
limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
pkgs = {}
for name, fl in (("Devtools A", ids["Devtools with apps"]), ("Devtools B", ids["Devtools without"])):
    old = next((p for p in pk["items"] if p["name"] == name), None)
    if old:
        api("DELETE", f"/packages/{old['id']}")
    st, p = api("POST", "/packages", {"name": name, "feature_list_id": fl, "limits": limits})
    pkgs[name] = p["id"]
accts = {}
for user, pkg in (("dev1", "Devtools A"), ("dev2", "Devtools B")):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": pkgs[pkg], "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login("dev1", PW)
u2.login("dev2", PW)


def run(sess, acct, tool, action, folder="public_html"):
    st, r = sess.call("POST", f"/accounts/{acct}/tools/run", {"tool": tool, "action": action, "folder": folder})
    if st != 202:
        return st, r
    return st, sess.wait_job(r["job_id"])


st, r = run(u2, accts["dev2"], "wp", "version")
check(st == 403, "without the apps feature: refused", f"{st} {r}")
st, r = run(u1, accts["dev2"], "wp", "version")
check(st == 404, "another's account: not found", f"{st}")
for folder in ("../dev2", "/etc", "public_html/../.."):
    st, r = run(u1, accts["dev1"], "wp", "version", folder)
    check(st == 400, f"folder {folder} refused", f"{st} {r}")
st, r = run(u1, accts["dev1"], "composer", "exec")
check(st == 400, "an action not on the list is refused", f"{st}")

st, j = run(u1, accts["dev1"], "wp", "version")
res = j.get("result") or {}
check(j["status"] == "succeeded" and res.get("exit_code") == 0 and "WP-CLI 2.12.0" in res.get("output", ""), "WP-CLI runs", str(j)[:400])
st, j = run(u1, accts["dev1"], "wp", "core-version")
res = j.get("result") or {}
check(res.get("exit_code", 0) != 0 and "WordPress" in res.get("output", ""), "no WordPress there: WP-CLI says so", str(res)[:300])

as_user("dev1", "/home/dev1/public_html/composer.json", '{"name": "xcp/devtools-test", "description": "XCP test", "license": "MIT", "require": {}, "autoload": {"psr-4": {"App\\\\": "src/"}}}\n')
st, j = run(u1, accts["dev1"], "composer", "install")
res = j.get("result") or {}
auto = "/home/dev1/public_html/vendor/autoload.php"
check(res.get("exit_code") == 0 and os.path.exists(auto), "composer install makes vendor/autoload.php", str(res)[:400])
check(os.path.exists(auto) and pwd.getpwuid(os.stat(auto).st_uid).pw_name == "dev1", "as the account's user")
st, j = run(u1, accts["dev1"], "composer", "validate")
check((j.get("result") or {}).get("exit_code") == 0, "composer validate", str(j.get("result"))[:300])

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
for pid in pkgs.values():
    api("DELETE", f"/packages/{pid}")
for fid in ids.values():
    api("DELETE", f"/feature-lists/{fid}")
finish()
