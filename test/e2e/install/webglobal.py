#!/usr/bin/env python3
"""End-to-end test of the global web server settings (ADM-WEB-02) and the
PHP-FPM pool defaults (ADM-WEB-06), run as root on a server where XCP is
installed: Apache gets global.conf and keeps working, security headers reach
a site, pool settings rewrite every pool, a package's PHP workers win, bad
values are refused, and the defaults come back at the end."""
import glob, http.client, subprocess, time

from xcpe2e import Session, admin, as_user, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "webglobal test password 1234"
CONF = "/etc/apache2/xcp/global.conf"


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


def pool(user):
    for f in glob.glob("/etc/php/*/fpm/pool.d/*.conf"):
        s = open(f).read()
        if f"user = {user}\n" in s:
            return s
    return ""


def wait_pool(user, want):
    s = ""
    for _ in range(60):
        s = pool(user)
        if all(w in s for w in want):
            return s
        time.sleep(0.5)
    return s


st, before = api("GET", "/server/web")
check(st == 200 and before["pm"] == "ondemand" and before["max_request_workers"] >= 25, "the settings have defaults", str(before))

# Accounts: one on the Default package, one on a package with 7 PHP workers.
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("phw1", "phw2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, fl = api("GET", "/feature-lists")
st, pk = api("GET", "/packages")
wpkg = next((p for p in pk["items"] if p["name"] == "PHPWorkers"), None)
if not wpkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False, "php_workers": 7})
    st, wpkg = api("POST", "/packages", {"name": "PHPWorkers", "feature_list_id": fl["items"][0]["id"], "limits": limits})
    check(st == 201 and wpkg["limits"]["php_workers"] == 7, "a package with 7 PHP workers", f"{st} {wpkg}")
st, a1 = api("POST", "/accounts", {"username": "phw1", "domain": "phw1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(a1["job_id"])
st, a2 = api("POST", "/accounts", {"username": "phw2", "domain": "phw2.xcp.test", "package_id": wpkg["id"], "password": PW})
wait_job(a2["job_id"])
as_user("phw1", "/home/phw1/public_html/index.php", "<?php echo 'ok';")
p1 = wait_pool("phw1", ["pm = ondemand"])
check("pm = ondemand" in p1 and "pm.process_idle_timeout = 30s" in p1, "a new pool is ondemand", p1)
check("pm.max_children = 7\n" in wait_pool("phw2", ["pm.max_children = 7"]), "the package's PHP workers", pool("phw2"))

# Refused values.
for bad, what in ((dict(before, max_request_workers=5), "too few workers"), (dict(before, frame_options="ALLOW-FROM x"), "a bad X-Frame-Options"),
                  (dict(before, referrer_policy='x"\nHeader set A b'), "an injected header"), (dict(before, pm="adaptive"), "an unknown process manager"),
                  (dict(before, max_children=500), "too many PHP workers")):
    st, r = api("PUT", "/server/web", bad)
    check(st == 400, f"{what} is refused", f"{st} {r}")
user = Session()
user.login("phw1", PW)
st, _ = user.call("PUT", "/server/web", before)
check(st == 403, "customers cannot change them", f"{st}")

# Apache settings.
new = dict(before, http2=True, nosniff=True, frame_options="SAMEORIGIN", referrer_policy="strict-origin-when-cross-origin", hide_version=True,
           max_request_workers=200, keep_alive_timeout=3)
st, r = api("PUT", "/server/web", new)
check(st == 200 and r["http2"] and r["frame_options"] == "SAMEORIGIN", "the admin saves them", f"{st} {r}")
conf = open(CONF).read()
check("Protocols h2 http/1.1" in conf and "KeepAliveTimeout 3" in conf and "MaxRequestWorkers 200" in conf and "ServerTokens Prod" in conf, "global.conf has them", conf)
check(subprocess.run(["apachectl", "-t"], capture_output=True).returncode == 0, "Apache accepts the configuration")
check("http2_module" in subprocess.run(["apachectl", "-M"], capture_output=True, text=True).stdout, "mod_http2 is loaded")
time.sleep(1)
h = headers("phw1.xcp.test")
check(h.get("x-content-type-options") == "nosniff" and h.get("x-frame-options") == "SAMEORIGIN" and h.get("referrer-policy") == "strict-origin-when-cross-origin",
      "the site sends the security headers", str(h))
check(h.get("server") == "Apache", "the version is hidden", h.get("server", ""))

# Pool defaults: dynamic with 4 workers; the package's 7 still wins.
new = dict(new, pm="dynamic", max_children=4, max_requests=800, terminate_timeout=120)
st, r = api("PUT", "/server/web", new)
check(st == 200 and r["pm"] == "dynamic", "the admin changes the pool defaults", f"{st} {r}")
p1 = wait_pool("phw1", ["pm = dynamic", "pm.max_children = 4\n"])
check("pm = dynamic" in p1 and "pm.max_children = 4\n" in p1 and "pm.max_requests = 800" in p1 and "request_terminate_timeout = 120s" in p1, "every pool is rewritten", p1)
p2 = wait_pool("phw2", ["pm = dynamic"])
check("pm = dynamic" in p2 and "pm.max_children = 7\n" in p2, "the package's PHP workers still win", p2)
time.sleep(1)
st, body = site("phw1.xcp.test", "/index.php")
check(st == 200 and body == "ok", "the site still serves PHP", f"{st} {body[:200]}")

# Back to how it was.
st, r = api("PUT", "/server/web", before)
check(st == 200 and r == before, "back to the defaults", f"{st} {r}")
check("Protocols" not in open(CONF).read(), "HTTP/2 is off again", open(CONF).read())
check("pm = ondemand" in wait_pool("phw1", ["pm = ondemand"]), "the pool is ondemand again", pool("phw1"))
st, r = api("GET", "/audit?action=server.web&limit=5")
check(len(r["items"]) >= 3, "the changes are audited", str(r)[:200])

for a, name in ((a1, "phw1"), (a2, "phw2")):
    st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": name})
    wait_job(t["job_id"])
api("DELETE", f"/packages/{wpkg['id']}")
finish()
