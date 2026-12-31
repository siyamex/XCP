#!/usr/bin/env python3
"""End-to-end test of installing and removing PHP versions (ADR-0248), run as root on a server where XCP is installed. It downloads from
packages.sury.org: a site on the server's default stays on its version, a second site runs the new one with its extensions, the command
line's php does not change, a version in use cannot be removed, and an unused one can."""
import os, subprocess, time

from xcpe2e import admin, as_user, check, finish, site

s = admin()
api = s.call
PW = "phpversions test password 1"


def follow(job):
    for _ in range(900):
        st, o = api("GET", "/server/php")
        if st == 200 and not o["running"] and o["last"]["job_id"] == job:
            return o
        time.sleep(1)
    return o


def have(o):
    return [v["version"] for v in o["items"] if v["installed"]]


def make(name, version=""):
    st, a = api("POST", "/accounts", {"username": name, "domain": name + ".xcp.test", "package_id": package, "password": PW, "php_version": version})
    if st not in (201, 202):
        return st, a
    s.wait_job(a["job_id"])
    as_user(name, f"/home/{name}/public_html/v.php", "<?php echo PHP_MAJOR_VERSION, '.', PHP_MINOR_VERSION, '|', implode(',', array_map('strtolower', get_loaded_extensions()));")
    return st, a


def runs(name, version):
    for _ in range(40):
        st, body = site(name + ".xcp.test", "/v.php")
        if st == 200 and body.startswith(version + "|"):
            return body
        time.sleep(0.5)
    return ""


package = next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")["id"]
st, o = api("GET", "/server/php")
old = have(o)
check(st == 200 and o["installable"] and len(old) >= 1, "the versions", str(o)[:300])
new = os.environ.get("XCP_E2E_PHP") or ("8.5" if "8.5" not in old else "8.4")
default = next(v["version"] for v in o["items"] if v["default"])
cli = os.path.realpath("/usr/bin/php")
make("phpold1")
check(runs("phpold1", default) != "", f"a site without a choice runs {default}")

check(api("POST", f"/server/php/{default}")[0] == 409, "the installed version is not installed again")
check(api("POST", "/server/php/4.4")[0] == 400, "a version that does not exist is refused")
check(api("DELETE", f"/server/php/{default}")[0] == 409, "the default cannot be removed")
st, r = api("POST", f"/server/php/{new}")
check(st == 202, f"PHP {new} is being installed", f"{st} {r}")
check(api("POST", f"/server/php/{new}")[0] == 409, "one at a time")
o = follow(r["job_id"])
check(o["last"]["status"] == "succeeded" and have(o) == sorted(old + [new]), f"PHP {new} is there", str(o)[:1500])
check(next(v["version"] for v in o["items"] if v["default"]) == default, f"the default is still {default}")
check(os.path.realpath("/usr/bin/php") == cli, "so is the command line's php", os.path.realpath("/usr/bin/php"))
up = subprocess.run(["apt-get", "update"], capture_output=True, text=True)
check(up.returncode == 0 and "NO_PUBKEY" not in up.stdout + up.stderr and "not signed" not in up.stdout + up.stderr, "apt trusts the source", (up.stdout + up.stderr)[-500:])
check(runs("phpold1", default) != "", "the old site still runs its version")
st, a = make("phpnew1", new)
body = runs("phpnew1", new)
missing = [e for e in ("mysqli", "pdo_mysql", "mbstring", "gd", "zip", "curl", "intl", "dom", "zend opcache", "redis") if e not in body.split("|")[-1].split(",")]
check(body != "" and not missing, f"a site on {new} works, with the extensions", f"{st} {str(a)[:200]} missing {missing}")
check(all(subprocess.run(["systemctl", "is-active", f"php{v}-fpm"], capture_output=True, text=True).stdout.strip() == "active" for v in old + [new]), "both PHP-FPM run")
open_pools = subprocess.run("for f in /usr/sbin/php-fpm[0-9]*; do v=${f##*fpm}; [ -S /run/php/php$v-fpm.sock ] && echo $v; done", shell=True, capture_output=True, text=True).stdout.split()
check(not open_pools, "the default pool of every version is closed (ADR-0267)", str(open_pools))
check(api("DELETE", f"/server/php/{new}")[0] == 409, "a version a site uses cannot be removed")

# The installer run again (every update of XCP does it) leaves phpMyAdmin and webmail on the version they have.
subprocess.run(["/opt/xcp/xcp-install", "--hostname", "panel.test.example"], check=True, capture_output=True)
pools = subprocess.run("ls /etc/php/*/fpm/pool.d/xcp_phpmyadmin.conf /etc/php/*/fpm/pool.d/xcp_roundcube.conf", shell=True, capture_output=True, text=True).stdout.split()
check(len(pools) == 2 and not any(f"/{new}/" in p for p in pools), "phpMyAdmin and webmail stay where they are", str(pools))
s = admin()
api = s.call

for name in ("phpnew1", "phpold1"):
    i = next(x["id"] for x in api("GET", "/accounts")[1]["items"] if x["username"] == name)
    s.wait_job(api("POST", f"/accounts/{i}/terminate", {"confirm": name})[1]["job_id"])
st, r = api("DELETE", f"/server/php/{new}")
check(st == 202, f"PHP {new} is being removed", f"{st} {r}")
o = follow(r["job_id"])
check(o["last"]["status"] == "succeeded" and have(o) == old, "it is gone, the others are not", str(o)[:1500])
finish()
