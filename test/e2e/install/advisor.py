#!/usr/bin/env python3
"""End-to-end test of the security advisor (ADM-SEC-06, ADR-0068), run as
root on a server where XCP is installed: the checks read what SSH really
does and who may run the compilers; a weakened server shows the findings;
a fix button changes the real thing (sshd -T, whether an account can run
gcc); where a fix would lock root out there is no button; a customer
cannot use the advisor. The SSH and compiler settings and root's keys are
put back at the end."""
import glob, os, shutil, subprocess, tempfile

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "advisor test password 1234"
ROOT_KEYS = "/root/.ssh/authorized_keys"


def sshd(name):
    out = subprocess.run(["sshd", "-T"], capture_output=True, text=True).stdout
    return dict(l.split(" ", 1) for l in out.splitlines() if " " in l).get(name, "")


def checks():
    st, r = api("GET", "/server/advisor")
    return st, {c["id"]: c for c in (r or {}).get("items", [])}


def setting(key):
    st, items = api("GET", "/server/settings")
    return {i["key"]: i["value"] for i in items["items"]}[key]


# sshd need not run: Ubuntu starts it on demand, and a stopped one reads its settings when it starts.
def unit_state(unit):
    return tuple(subprocess.run(["systemctl", cmd, unit], capture_output=True, text=True).stdout.strip() for cmd in ("is-active", "is-enabled"))


ssh_units_before = {u: unit_state(u) for u in ("ssh.service", "ssh.socket")}
orig = {k: setting(k) for k in ("ssh.root_login", "ssh.password_auth", "security.restrict_compilers")}
had_keys = os.path.exists(ROOT_KEYS)
saved_keys = open(ROOT_KEYS, "rb").read() if had_keys else b""
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "adv1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "adv1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "adv1", "domain": "adv1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
aid = a["id"]
try:
    # Only admins.
    user = Session()
    user.login("adv1", PW)
    st, _ = user.call("GET", "/server/advisor")
    check(st == 403, "a customer cannot read the advisor", f"{st}")
    st, _ = user.call("POST", "/server/advisor/os_updates/fix")
    check(st == 403, "or use a fix", f"{st}")

    st, c = checks()
    check(st == 200 and len(c) >= 14 and all(x["status"] in ("ok", "info", "warn", "crit", "unknown") for x in c.values()), "the advisor lists its checks", f"{st} {list(c)}")
    check(c["ssh_root_login"]["status"] != "unknown" and c["ssh_drift"]["status"] != "unknown", "SSH is read from the server", str(c["ssh_root_login"]))
    check(c["open_relay"]["status"] in ("ok", "info"), "the mail server does not relay for anyone", str(c["open_relay"]))
    st, r = api("POST", "/server/advisor/nope/fix")
    check(st == 404, "a fix of a check that does not exist is refused", f"{st}")
    st, r = api("POST", "/server/advisor/firewall/fix")
    check(st == 409, "a check without a fix button has no fix", f"{st}")

    # Root without a key: the finding stays, there is no button.
    if had_keys:
        os.rename(ROOT_KEYS, ROOT_KEYS + ".advisor-save")
    st, r = api("PUT", "/server/settings", {"values": {"ssh.root_login": "yes"}})
    check(st == 200, "the admin weakens root login for the test", f"{st} {r}")
    check(sshd("permitrootlogin") == "yes", "sshd really allows root with a password", sshd("permitrootlogin"))
    st, c = checks()
    check(c["ssh_root_login"]["status"] == "crit" and not c["ssh_root_login"]["can_fix"], "weak, and no button while root has no key", str(c["ssh_root_login"]))
    st, r = api("POST", "/server/advisor/ssh_root_login/fix")
    check(st == 409 and sshd("permitrootlogin") == "yes", "a fix that would lock root out is refused", f"{st}")

    # With a key the button works, and sshd changes.
    d = tempfile.mkdtemp()
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", d + "/k"], check=True)
    os.makedirs("/root/.ssh", mode=0o700, exist_ok=True)
    shutil.copy(d + "/k.pub", ROOT_KEYS)
    os.chmod(ROOT_KEYS, 0o600)
    st, c = checks()
    check(c["ssh_root_login"]["status"] == "crit" and c["ssh_root_login"]["can_fix"], "with a key the fix button is there", str(c["ssh_root_login"]))
    st, r = api("POST", "/server/advisor/ssh_root_login/fix")
    check(st == 200 and r["status"] == "ok", "the fix works and the check is fine again", f"{st} {r}")
    check(sshd("permitrootlogin") in ("prohibit-password", "without-password"), "sshd really allows root with a key only", sshd("permitrootlogin"))

    # Drift: a drop-in file that sshd reads before XCP's overrides what the panel set.
    drop = "/etc/ssh/sshd_config.d/00-advisor-e2e.conf"
    open("/etc/ssh/sshd_config.d/00-advisor-e2e.conf", "w").write("PermitRootLogin yes\n")
    try:
        subprocess.run(["systemctl", "reload", "ssh"], capture_output=True)
        st, c = checks()
        check(c["ssh_drift"]["status"] == "warn" and c["ssh_root_login"]["status"] == "crit", "a file that overrides the panel is found", f"{c['ssh_drift']} {c['ssh_root_login']}")
    finally:
        os.remove(drop)
        subprocess.run(["systemctl", "reload", "ssh"], capture_output=True)
    st, c = checks()
    check(c["ssh_drift"]["status"] == "ok", "and it is gone when the file is", str(c["ssh_drift"]))

    # Compilers: any account can run gcc until the fix.
    if shutil.which("gcc"):
        st, r = api("PUT", "/server/settings", {"values": {"security.restrict_compilers": False}})
        run = lambda: subprocess.run(["runuser", "-u", "adv1", "--", "gcc", "--version"], capture_output=True, text=True, cwd="/")
        check(run().returncode == 0, "an account can run gcc")
        st, c = checks()
        check(c["compilers"]["status"] == "warn" and c["compilers"]["can_fix"], "the open compilers are found", str(c["compilers"]))
        st, r = api("POST", "/server/advisor/compilers/fix")
        check(st == 200 and r["status"] == "ok", "the fix restricts them", f"{st} {r}")
        out = run()
        check(out.returncode != 0 and "ermission denied" in out.stderr, "now an account cannot run gcc", out.stderr[:120])
    else:
        print("NOTE no compiler installed: that check is skipped")

    # A fix that goes through the settings is audited.
    st, ev = api("GET", "/audit?action=advisor.fix&limit=10")
    check(st == 200 and len(ev["items"]) >= 2, "the fixes are in the audit log", f"{st} {str(ev)[:200]}")
finally:
    api("PUT", "/server/settings", {"values": {"ssh.password_auth": orig["ssh.password_auth"], "ssh.root_login": orig["ssh.root_login"], "security.restrict_compilers": orig["security.restrict_compilers"]}})
    for f in glob.glob(ROOT_KEYS + ".advisor-save"):
        os.replace(f, ROOT_KEYS)
    if not had_keys and os.path.exists(ROOT_KEYS):
        os.remove(ROOT_KEYS)
    elif had_keys:
        open(ROOT_KEYS, "wb").write(saved_keys)
    after = {u: unit_state(u) for u in ssh_units_before}
    check(after == ssh_units_before, "the test left sshd as it found it", f"{ssh_units_before} -> {after}")
    st, existing = api("GET", "/accounts")
    for x in existing["items"]:
        if x["username"] == "adv1":
            st, t = api("POST", f"/accounts/{x['id']}/terminate", {"confirm": "adv1"})
            wait_job(t["job_id"])
finish()
