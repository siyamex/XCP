#!/usr/bin/env python3
"""End-to-end test of PHP extensions per account (USR-WEB-03, ADR-0100), run as root
on a server where XCP is installed: an account that turns extensions off, or on one
that is installed but not loaded, runs in a PHP-FPM master of its own that really
loads or does not load them, while another account keeps the shared one; going back
removes the master; the choice is limited to the admin's list and to packages
with the feature."""
import json, os, subprocess, time

from xcpe2e import PHP, Session, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "phpext test password 1234"
CONFD = f"/etc/php/{PHP}/fpm/conf.d"
FFI = f"{CONFD}/20-ffi.ini"
SCRIPT = "<?php echo json_encode([extension_loaded('calendar'), extension_loaded('exif'), extension_loaded('ffi')]);"


def sh(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True)


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("pex"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            if st == 202:
                wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("pex"):
            api("DELETE", f"/backups/{o['id']}")
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "PexExt":
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "pex-ext":
            api("DELETE", f"/feature-lists/{f['id']}")


def loaded(host):
    for _ in range(30):
        st, body = site(host, "/ext.php")
        if st == 200 and body.startswith("["):
            return json.loads(body)
        time.sleep(1)
    return None


def wait_loaded(host, want, tries=30):
    got = None
    for _ in range(tries):
        got = loaded(host)
        if got == want:
            return got
        time.sleep(1)
    return got


def put_ext(s, acct, enable, disable):
    st, r = s.call("PUT", f"/accounts/{acct}/php-extensions", {"enable": enable, "disable": disable})
    if st == 200 and r.get("job_id"):
        wait_job(r["job_id"])
    return st, r


clean()
st, setting_before = api("GET", "/server/settings")
before = next((s["value"] for s in setting_before["items"] if s["key"] == "php.user_extensions"), "")
ffi_was_loaded = os.path.islink(FFI) or os.path.exists(FFI)
try:
    # ffi is installed but not loaded by default, so there is something to turn on.
    if ffi_was_loaded:
        target = os.readlink(FFI) if os.path.islink(FFI) else None
        os.remove(FFI)
        sh("systemctl", "restart", f"php{PHP}-fpm")
    st, r = api("PUT", "/server/settings", {"values": {"php.user_extensions": "calendar, exif,ffi"}})
    check(st == 200, "the admin lists the extensions customers may choose", f"{st} {r}")
    st, r = api("PUT", "/server/settings", {"values": {"php.user_extensions": "Bad Name"}})
    check(st == 400, "a bad list is refused", f"{st}")

    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    st, fls = api("GET", "/feature-lists")
    feats = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
    st, fl = api("POST", "/feature-lists", {"name": "pex-ext", "features": sorted(set(feats) | {"php_extensions"})})
    st, pkg = api("POST", "/packages", {"name": "PexExt", "feature_list_id": fl["id"], "limits": base["limits"]})
    ids, sess = {}, {}
    for name, package in (("pex1", pkg["id"]), ("pex2", pkg["id"]), ("pex3", base["id"])):
        st, a = api("POST", "/accounts", {"username": name, "domain": f"{name}.xcp.test", "package_id": package, "password": PW})
        wait_job(a["job_id"])
        ids[name] = a["id"]
        s = Session()
        s.login(name, PW)
        sess[name] = s
        with open(f"/home/{name}/public_html/ext.php", "w") as f:
            f.write(SCRIPT)
        os.system(f"chown {name}:{name} /home/{name}/public_html/ext.php")

    st, v = sess["pex3"].call("GET", f"/accounts/{ids['pex3']}/php-extensions")
    check(st == 403, "a package without the feature has no choice", f"{st}")
    st, v = sess["pex1"].call("GET", f"/accounts/{ids['pex1']}/php-extensions")
    names = {e["name"]: e for e in v.get("extensions", [])}
    check(st == 200 and set(names) == {"calendar", "exif", "ffi"} and names["calendar"]["default_on"] and not names["ffi"]["default_on"] and not names["ffi"]["on"],
          "the account sees the extensions on the list and how they are loaded", f"{st} {v}")
    check(loaded("pex1.xcp.test") == [True, True, False] and loaded("pex2.xcp.test") == [True, True, False], "at first the shared PHP-FPM serves both")

    st, r = put_ext(sess["pex1"], ids["pex1"], [], ["opcache"])
    check(st == 400, "an extension that is not on the list is refused", f"{st} {r}")
    st, r = put_ext(sess["pex1"], ids["pex1"], ["calendar"], ["calendar"])
    check(st == 400, "on and off at once is refused", f"{st}")
    st, r = put_ext(sess["pex1"], ids["pex1"], ["ffi"], ["calendar"])
    check(st == 200, "turning ffi on and calendar off", f"{st} {r}")
    check(loaded("pex1.xcp.test") == [False, True, True], "its PHP loads ffi and not calendar", str(loaded("pex1.xcp.test")))
    check(wait_loaded("pex2.xcp.test", [True, True, False]) == [True, True, False], "another account's PHP is as before")
    unit = f"xcp-fpm-pex1-{PHP}.service"
    check(sh("systemctl", "is-active", unit).stdout.strip() == "active", "it runs in a PHP-FPM master of its own", sh("systemctl", "is-active", unit).stdout)
    check(not os.path.exists(f"/etc/php/{PHP}/fpm/pool.d/xcp-pex1.conf") and os.path.exists(f"/etc/xcp/fpm/pex1/{PHP}/pool.d/xcp-pex1.conf"), "its pool moved out of the shared one")
    ini = sorted(os.listdir(f"/etc/xcp/fpm/pex1/{PHP}/conf.d"))
    check("20-calendar.ini" not in ini and any(n.endswith("-ffi.ini") for n in ini) and "20-exif.ini" in ini, "with an ini folder of its own", str(ini))

    # A change of the selection while it has a master of its own.
    st, r = put_ext(sess["pex1"], ids["pex1"], [], ["calendar", "exif"])
    check(st == 200 and loaded("pex1.xcp.test") == [False, False, False], "a changed choice takes effect", str(loaded("pex1.xcp.test")))

    # The admin shortens the list: what is no longer on it stops applying.
    st, r = api("PUT", "/server/settings", {"values": {"php.user_extensions": "calendar"}})
    for _ in range(60):
        if loaded("pex1.xcp.test") == [False, True, False]:
            break
        time.sleep(1)
    check(loaded("pex1.xcp.test") == [False, True, False], "an extension the admin took off the list is loaded again", str(loaded("pex1.xcp.test")))
    api("PUT", "/server/settings", {"values": {"php.user_extensions": "calendar,exif,ffi"}})

    # Back to the shared PHP-FPM.
    st, r = put_ext(sess["pex1"], ids["pex1"], [], [])
    check(st == 200 and loaded("pex1.xcp.test") == [True, True, False], "clearing the choice returns it to the shared PHP-FPM", str(loaded("pex1.xcp.test")))
    check(sh("systemctl", "is-active", unit).stdout.strip() != "active" and not os.path.exists("/etc/xcp/fpm/pex1") and not os.path.exists(f"/etc/systemd/system/{unit}")
          and os.path.exists(f"/etc/php/{PHP}/fpm/pool.d/xcp-pex1.conf"), "its master and files are gone and the shared pool is back")

    # Terminating an account with a master of its own removes it.
    put_ext(sess["pex2"], ids["pex2"], [], ["exif"])
    check(sh("systemctl", "is-active", f"xcp-fpm-pex2-{PHP}.service").stdout.strip() == "active", "another account gets its own master")
    st, t = api("POST", f"/accounts/{ids['pex2']}/terminate", {"confirm": "pex2"})
    wait_job(t["job_id"])
    check(sh("systemctl", "is-active", f"xcp-fpm-pex2-{PHP}.service").stdout.strip() != "active" and not os.path.exists("/etc/xcp/fpm/pex2"), "terminating it removes the master")
    st, t = api("POST", f"/accounts/{ids['pex1']}/terminate", {"confirm": "pex1"})
    wait_job(t["job_id"])
finally:
    api("PUT", "/server/settings", {"values": {"php.user_extensions": before}})
    if ffi_was_loaded:
        if target:
            os.symlink(target, FFI)
        sh("systemctl", "restart", f"php{PHP}-fpm")
    clean()
finish()
