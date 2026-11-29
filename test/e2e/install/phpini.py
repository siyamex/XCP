#!/usr/bin/env python3
"""End-to-end test of the server-wide PHP settings per version (ADM-WEB-05),
run as root on a server where XCP is installed: values reach every site of
that PHP version, a domain's own value still wins, the pools' security
settings cannot be changed, and clearing goes back to the defaults."""
import os, time

from xcpe2e import Session, admin, as_user, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "phpini test password 1234"

st, vs = api("GET", "/server/php-versions")
ver = vs["items"][-1]
st, before = api("GET", f"/server/php/{ver}/ini")
check(st == 200 and "disable_functions" in before["keys"] and "open_basedir" not in before["keys"], "the settings of PHP " + ver, str(before)[:200])

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "phi1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "phi1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, a = api("POST", "/accounts", {"username": "phi1", "domain": "phi1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(a["job_id"])
as_user("phi1", "/home/phi1/public_html/ini.php",
        "<?php echo ini_get('memory_limit'), '|', ini_get('disable_functions'), '|', ini_get('expose_php'), '|', function_exists('shell_exec') && is_callable('shell_exec') ? 'callable' : 'blocked';")


def ini():
    for _ in range(20):
        st, body = site("phi1.xcp.test", "/ini.php")
        if st == 200:
            return body
        time.sleep(0.5)
    return body


default = ini()
check(default.count("|") == 3, "the site reports its settings", default)

st, r = api("PUT", f"/server/php/{ver}/ini", {"values": {"open_basedir": "/"}})
check(st == 400, "a pool's security setting is refused", f"{st} {r}")
st, r = api("PUT", f"/server/php/{ver}/ini", {"values": {"disable_functions": "exec\nauto_prepend_file=/tmp/x"}})
check(st == 400, "so is a value with a new line", f"{st} {r}")
st, r = api("PUT", "/server/php/4.4/ini", {"values": {"memory_limit": "300M"}})
check(st == 400, "and a version not installed", f"{st} {r}")
user = Session()
user.login("phi1", PW)
st, _ = user.call("GET", f"/server/php/{ver}/ini")
check(st == 403, "customers cannot read them", f"{st}")

st, r = api("PUT", f"/server/php/{ver}/ini", {"values": {"memory_limit": "300M", "disable_functions": "shell_exec,system", "expose_php": "Off"}})
check(st == 200 and r["values"].get("memory_limit") == "300M" and len(r["values"]) == 3, "the admin sets three", f"{st} {r}")
path = f"/etc/php/{ver}/fpm/conf.d/99-xcp.ini"
check(os.path.exists(path) and "memory_limit = 300M" in open(path).read(), "they are in PHP-FPM's conf.d", path)
time.sleep(1)
body = ini()
check(body.startswith("300M|shell_exec,system|") and body.endswith("|blocked"), "the site has them", body)

# The domain's own value wins over the server's.
st, doms = api("GET", f"/accounts/{a['id']}/domains")
dom = doms["items"][0]
st, r = api("PUT", f"/domains/{dom['id']}/php", {"version": "", "ini": {"memory_limit": "200M"}})
check(st == 202 and wait_job(r["job_id"])["status"] == "succeeded", "the domain sets its own memory_limit", f"{st} {r}")
time.sleep(1)
body = ini()
check(body.startswith("200M|shell_exec,system|"), "and keeps the server's other values", body)

st, r = api("PUT", f"/server/php/{ver}/ini", {"values": before["values"]})
check(st == 200 and r["values"] == before["values"], "back to how it was", f"{st} {r}")
if not before["values"]:
    check(not os.path.exists(path), "the file is gone", path)
st, r = api("PUT", f"/domains/{dom['id']}/php", {"version": "", "ini": {}})
wait_job(r["job_id"])
time.sleep(1)
check(ini() == default, "the site has its defaults again", ini())
st, r = api("GET", "/audit?action=server.php_ini&limit=5")
check(len(r["items"]) >= 2, "the changes are audited", str(r)[:200])

st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "phi1"})
wait_job(t["job_id"])
finish()
