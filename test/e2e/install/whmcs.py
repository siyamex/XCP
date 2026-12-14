#!/usr/bin/env python3
"""End-to-end test of the WHMCS server module (ADM-DEV-05, ADR-0112), run as root on a server where XCP is
installed and PHP (CLI, with curl) is available. The module in integrations/whmcs is loaded the way WHMCS loads it
and called with the parameters WHMCS gives: the connection test, create, change password, change package, suspend,
unsuspend and terminate, all against the real API with a real API token. A read-only token, a wrong token, a
missing package and an unreachable server are answered with a message, not a crash."""
import json, os, shutil, subprocess, sys, tempfile

from xcpe2e import admin, check, finish, ADMIN_PASSWORD

if not shutil.which("php"):
    print("SKIP no php on this server")
    sys.exit(0)
admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
_repo = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "..", "integrations", "whmcs", "modules", "servers", "xcp", "xcp.php")
MODULE = os.environ.get("XCP_WHMCS_MODULE") or (_repo if os.path.exists(_repo) else "/opt/xcp/whmcs/xcp.php")
USER = "whm1"
PW = "whmcs e2e account password 1234"

HARNESS = r"""<?php
define('WHMCS', true);
require $argv[1];
$params = json_decode($argv[3], true);
$fn = 'xcp_' . $argv[2];
echo json_encode($fn($params));
"""


def call(fn, params):
    d = tempfile.mkdtemp()
    h = os.path.join(d, "h.php")
    open(h, "w").write(HARNESS)
    r = subprocess.run(["php", h, MODULE, fn, json.dumps(params)], capture_output=True, text=True)
    try:
        return json.loads(r.stdout)
    except ValueError:
        return f"PHP: {r.stdout} {r.stderr}"


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] == USER:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("WhmA", "WhmB"):
            api("DELETE", f"/packages/{p['id']}")
    st, tk = api("GET", "/me/tokens")
    for t in (tk or {}).get("items", []):
        if t["name"].startswith("whmcs-e2e"):
            api("DELETE", f"/me/tokens/{t['id']}")


clean()
try:
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    for n in ("WhmA", "WhmB"):
        st, p = api("POST", "/packages", {"name": n, "feature_list_id": base["feature_list_id"], "limits": base["limits"]})
        check(st == 201, f"package {n}", f"{st} {p}")
    st, wr = api("POST", "/me/tokens", {"name": "whmcs-e2e", "scope": "write", "password": ADMIN_PASSWORD})
    check(st == 201 and wr.get("secret"), "a write token", f"{st}")
    st, ro = api("POST", "/me/tokens", {"name": "whmcs-e2e-ro", "scope": "read", "password": ADMIN_PASSWORD})
    check(st == 201, "a read token", f"{st}")

    def params(token=None, **kw):
        p = {"serverhostname": "127.0.0.1", "serverip": "", "serverport": "2443", "serversecure": "on", "serverinsecure": True,
             "serverpassword": token or wr["secret"], "username": USER, "domain": "whm1.xcp.test", "password": PW,
             "configoption1": "WhmA", "clientsdetails": {"email": "whm@example.test"}}
        p.update(kw)
        return p

    r = call("TestConnection", params())
    check(r == {"success": True, "error": ""}, "the connection test passes with a good token", f"{r}")
    r = call("TestConnection", params("xcp_00000000_" + "0" * 48))
    check(r["success"] is False and "401" in r["error"], "and fails, saying why, with a wrong one", f"{r}")
    r = call("TestConnection", params(serverport="1"))
    check(r["success"] is False and "not reachable" in r["error"], "and when the server is not there", f"{r}")

    r = call("CreateAccount", params(configoption1="NoSuchPackage"))
    check("no package" in r, "an unknown package is a message", f"{r}")
    check("read-only" in str(call("CreateAccount", params(ro["secret"]))).lower() or "403" in str(call("CreateAccount", params(ro["secret"]))), "a read-only token cannot create", "")
    r = call("CreateAccount", params())
    check(r == "success", "an account is created", f"{r}")
    st, lst = api("GET", f"/accounts?search={USER}")
    a = next((x for x in lst["items"] if x["username"] == USER), None)
    check(a is not None and a["package_name"] == "WhmA" and a["primary_domain"] == "whm1.xcp.test" and a["email"] == "whm@example.test", "with the package, domain and email of the order", f"{a}")
    for _ in range(60):
        st, a = api("GET", f"/accounts/{a['id']}")
        if a["status"] == "active":
            break
        import time; time.sleep(1)
    check(a["status"] == "active", "which becomes active", a["status"])
    r = call("CreateAccount", params())
    check(r != "success", "a second create of the same user is refused", f"{r}")

    from xcpe2e import Session
    NEWPW = "whmcs e2e changed password 5678"
    r = call("ChangePassword", params(password=NEWPW))
    check(r == "success", "the password is changed", f"{r}")
    s = Session()
    check(s.login(USER, NEWPW) == 200, "and the customer signs in with it", "")

    r = call("ChangePackage", params(configoption1="WhmB"))
    check(r == "success", "the package is changed", f"{r}")
    st, a = api("GET", f"/accounts/{a['id']}")
    check(a["package_name"] == "WhmB", "and the account has it", f"{a['package_name']}")

    r = call("SuspendAccount", params())
    check(r == "success", "the account is suspended", f"{r}")
    for _ in range(60):
        st, a = api("GET", f"/accounts/{a['id']}")
        if a["status"] == "suspended":
            break
        import time; time.sleep(1)
    check(a["status"] == "suspended", "and is", a["status"])
    check(call("SuspendAccount", params()) == "success", "a second suspend is not an error", "")
    r = call("UnsuspendAccount", params())
    check(r == "success", "unsuspended", f"{r}")
    for _ in range(60):
        st, a = api("GET", f"/accounts/{a['id']}")
        if a["status"] == "active":
            break
        import time; time.sleep(1)
    check(a["status"] == "active", "and active again", a["status"])

    tabs = call("AdminServicesTabFields", params())
    check("XCP account" in tabs and USER in tabs["XCP account"], "the admin page shows the account", f"{tabs}")

    r = call("TerminateAccount", params())
    check(r == "success", "the account is terminated", f"{r}")
    for _ in range(90):
        st, lst = api("GET", f"/accounts?search={USER}")
        if not any(x["username"] == USER for x in lst["items"]):
            break
        import time; time.sleep(1)
    check(not any(x["username"] == USER for x in lst["items"]), "and gone", "")
    check(call("TerminateAccount", params()) == "success", "terminating what is gone is not an error", "")
    check(call("SuspendAccount", params()) != "success", "suspending what is gone is a message", "")
finally:
    clean()
finish()
