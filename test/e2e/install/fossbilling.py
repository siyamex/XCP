#!/usr/bin/env python3
"""End-to-end test of the FOSSBilling server manager (ADM-DEV-05, ADR-0123), run as root on a server where XCP is installed and PHP (CLI, with curl)
is available. The adapter in integrations/fossbilling is loaded under a stand-in of FOSSBilling's Server_Manager (its 13 abstract methods as published, so
PHP checks the adapter's signatures; the real FOSSBilling was not run) and called the way FOSSBilling calls it, against the real API with a real token."""
import json, os, shutil, subprocess, sys, tempfile, time

from xcpe2e import admin, check, finish, ADMIN_PASSWORD, Session

if not shutil.which("php") or subprocess.run(["php", "-r", "exit(function_exists('curl_init') ? 0 : 1);"]).returncode != 0:
    print("SKIP no php with curl on this server")
    sys.exit(0)
admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
_repo = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "..", "integrations", "fossbilling", "library", "Server", "Manager", "Xcp.php")
MODULE = os.environ.get("XCP_FOSSBILLING_MODULE") or (_repo if os.path.exists(_repo) else "/opt/xcp/fossbilling/Xcp.php")
USER = "fbl1"
PW = "fossbilling e2e account password 1234"

HARNESS = r"""<?php
class Server_Exception extends Exception {}
class Server_Client { public function __construct(private string $e) {} public function getEmail() { return $this->e; } }
class Server_Package { public function __construct(private string $n, private array $c = []) {} public function getName() { return $this->n; } public function getCustomValue($k) { return $this->c[$k] ?? null; } }
class Server_Account {
    public function __construct(private array $a) {}
    public function getUsername() { return $this->a['username']; }
    public function getDomain() { return $this->a['domain']; }
    public function getPassword() { return $this->a['password']; }
    public function getClient() { return new Server_Client($this->a['email']); }
    public function getPackage() { return new Server_Package($this->a['package'], $this->a['custom'] ?? []); }
}
abstract class Server_Manager {
    protected array $_config = ['ip' => null, 'host' => null, 'secure' => false, 'username' => null, 'password' => null, 'accesshash' => null, 'port' => null];
    public function __construct(array $options) {
        foreach (['ip', 'host', 'secure', 'username', 'password', 'accesshash', 'port'] as $k) { if (isset($options[$k])) { $this->_config[$k] = $options[$k]; } }
        $this->init();
    }
    protected function init() {}
    abstract public function getLoginUrl(?Server_Account $account);
    abstract public function getResellerLoginUrl(?Server_Account $account);
    abstract public function testConnection();
    abstract public function createAccount(Server_Account $account);
    abstract public function synchronizeAccount(Server_Account $account);
    abstract public function suspendAccount(Server_Account $account);
    abstract public function unsuspendAccount(Server_Account $account);
    abstract public function cancelAccount(Server_Account $account);
    abstract public function changeAccountPassword(Server_Account $account, string $newPassword);
    abstract public function changeAccountUsername(Server_Account $account, string $newUsername);
    abstract public function changeAccountDomain(Server_Account $account, string $newDomain);
    abstract public function changeAccountIp(Server_Account $account, string $newIp);
    abstract public function changeAccountPackage(Server_Account $account, Server_Package $package);
}
require $argv[1];
$in = json_decode($argv[3], true);
try {
    $m = new Server_Manager_Xcp($in['config']);
    $acct = new Server_Account($in['account']);
    $args = ['changeAccountPassword' => [$acct, $in['arg'] ?? ''], 'changeAccountUsername' => [$acct, $in['arg'] ?? ''],
             'changeAccountDomain' => [$acct, $in['arg'] ?? ''], 'changeAccountIp' => [$acct, $in['arg'] ?? ''],
             'changeAccountPackage' => [$acct, new Server_Package($in['arg'] ?? '', $in['custom'] ?? [])]];
    $r = $m->{$argv[2]}(...($args[$argv[2]] ?? [$acct]));
    echo json_encode(['ok' => $r instanceof Server_Account ? 'account' : $r]);
} catch (Throwable $e) {
    echo json_encode(['error' => $e->getMessage(), 'class' => get_class($e)]);
}
"""


def call(fn, token=None, port="2443", account=None, arg=None, custom=None, **cfg):
    d = tempfile.mkdtemp()
    h = os.path.join(d, "h.php")
    open(h, "w").write(HARNESS)
    acct = {"username": USER, "domain": "fbl1.xcp.test", "password": PW, "email": "fbl@example.test", "package": "FblA"}
    acct.update(account or {})
    if custom and fn != "changeAccountPackage":
        acct["custom"] = custom  # the plan's custom parameters belong to the account's package
    config = {"host": "127.0.0.1", "port": port, "secure": False, "accesshash": token or wr["secret"]}
    config.update(cfg)
    r = subprocess.run(["php", h, MODULE, fn, json.dumps({"config": config, "account": acct, "arg": arg, "custom": custom or {}})], capture_output=True, text=True)
    try:
        return json.loads(r.stdout)
    except ValueError:
        return {"error": f"PHP: {r.stdout} {r.stderr}"}


def ok(r):
    return r.get("ok") is True or r.get("ok") == "account"


def status_is(want, secs=60):
    a = None
    for _ in range(secs):
        st, lst = api("GET", f"/accounts?search={USER}")
        a = next((x for x in lst["items"] if x["username"] == USER), None)
        if a and a["status"] == want:
            return a
        time.sleep(1)
    return a


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] in (USER, USER + "b"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("FblA", "FblB"):
            api("DELETE", f"/packages/{p['id']}")
    st, tk = api("GET", "/me/tokens")
    for t in (tk or {}).get("items", []):
        if t["name"].startswith("fossbilling-e2e"):
            api("DELETE", f"/me/tokens/{t['id']}")


clean()
try:
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    for n in ("FblA", "FblB"):
        st, p = api("POST", "/packages", {"name": n, "feature_list_id": base["feature_list_id"], "limits": base["limits"]})
        check(st == 201, f"package {n}", f"{st} {p}")
    st, wr = api("POST", "/me/tokens", {"name": "fossbilling-e2e", "scope": "write", "password": ADMIN_PASSWORD})
    check(st == 201 and wr.get("secret"), "a write token", f"{st}")
    st, ro = api("POST", "/me/tokens", {"name": "fossbilling-e2e-ro", "scope": "read", "password": ADMIN_PASSWORD})

    check(ok(call("testConnection")), "the connection test passes with a good token", f"{call('testConnection')}")
    r = call("testConnection", token="xcp_00000000_" + "0" * 48)
    check("401" in r.get("error", ""), "and fails, saying why, with a wrong one", f"{r}")
    r = call("testConnection", port="1")
    check("not reachable" in r.get("error", ""), "and when the server is not there", f"{r}")
    r = call("testConnection", token="", accesshash="", password="")
    check("no API token" in r.get("error", ""), "a server without a token is refused at once", f"{r}")

    r = call("createAccount", account={"package": "NoSuchPackage"})
    check("no package" in r.get("error", ""), "an unknown package is a message", f"{r}")
    r = call("createAccount", token=ro["secret"])
    check("error" in r, "a read-only token cannot create", f"{r}")
    r = call("createAccount", account={"package": "ignored"}, custom={"xcp_package": "FblA"})
    check(ok(r), "an account is created (the package from the plan's custom parameter)", f"{r}")
    st, lst = api("GET", f"/accounts?search={USER}")
    a = next((x for x in lst["items"] if x["username"] == USER), None)
    check(a is not None and a["package_name"] == "FblA" and a["primary_domain"] == "fbl1.xcp.test" and a["email"] == "fbl@example.test", "with the package, domain and email of the order", f"{a}")
    a = status_is("active")
    check(a and a["status"] == "active", "which becomes active", f"{a}")
    check("error" in call("createAccount"), "a second create of the same user is refused", "")
    check(ok(call("synchronizeAccount")) and "error" in call("synchronizeAccount", account={"username": "nobody1"}), "synchronising finds the account, and a missing one is an error", "")

    NEWPW = "fossbilling e2e changed password 5678"
    check(ok(call("changeAccountPassword", arg=NEWPW)), "the password is changed", "")
    check(Session().login(USER, NEWPW) == 200, "and the customer signs in with it", "")
    check(ok(call("changeAccountPackage", arg="FblB")), "the package is changed", "")
    st, a = api("GET", f"/accounts/{a['id']}")
    check(a["package_name"] == "FblB", "and the account has it", f"{a['package_name']}")

    check(ok(call("suspendAccount")), "the account is suspended", "")
    check(status_is("suspended")["status"] == "suspended", "and is", "")
    check(ok(call("suspendAccount")), "a second suspend is not an error", "")
    check(ok(call("unsuspendAccount")), "unsuspended", "")
    check(status_is("active")["status"] == "active", "and active again", "")

    check("error" in call("changeAccountDomain", arg="other.example") and "error" in call("changeAccountIp", arg="192.0.2.1"), "a domain or address change is refused with a reason", "")
    check(call("getLoginUrl").get("ok", "").startswith("https://127.0.0.1:2443"), "the login URL is the panel's", f"{call('getLoginUrl')}")

    check(ok(call("cancelAccount")), "the account is cancelled", "")
    for _ in range(90):
        st, lst = api("GET", f"/accounts?search={USER}")
        if not any(x["username"] == USER for x in lst["items"]):
            break
        time.sleep(1)
    check(not any(x["username"] == USER for x in lst["items"]), "and gone", "")
    check(ok(call("cancelAccount")), "cancelling what is gone is not an error", "")
    check("error" in call("suspendAccount"), "suspending what is gone is a message", "")
finally:
    clean()
finish()
