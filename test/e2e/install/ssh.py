#!/usr/bin/env python3
"""End-to-end test of SSH keys (USR-ADV-02), run as root on a server where
XCP is installed: a key added in the panel lands in the account's
~/.ssh/authorized_keys, owned by the account and readable by it only; it is
taken away while the account is suspended or its package has no shell, and a
link put in place of ~/.ssh is not followed. Where sshd runs, the key signs in."""
import os, pwd, shutil, stat, subprocess, tempfile, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "ssh test password 12345"


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("ssh1", "ssh2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("SSH full", "SSH none"):
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "SSH e2e":
            api("DELETE", f"/feature-lists/{f['id']}")


def keys_file(user):
    return f"/home/{user}/.ssh/authorized_keys"


def lines(user):
    try:
        return [l for l in open(keys_file(user)).read().splitlines() if l and not l.startswith("#")]
    except FileNotFoundError:
        return None


clean()
st, pk = api("GET", "/packages")
base = next(p for p in pk["items"] if p["name"] == "Default")
st, fls = api("GET", "/feature-lists")
features = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
st, fl = api("POST", "/feature-lists", {"name": "SSH e2e", "features": sorted(set(features) | {"ssh"})})
pkgs = {}
for shell in ("full", "none"):
    limits = dict(base["limits"], shell=shell)
    st, p = api("POST", "/packages", {"name": f"SSH {shell}", "feature_list_id": fl["id"], "limits": limits})
    check(st in (200, 201), f"a package with shell {shell}", f"{st} {p}")
    pkgs[shell] = p["id"]

accts = {}
for user, shell in (("ssh1", "full"), ("ssh2", "none")):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": pkgs[shell], "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
user = Session()
user.login("ssh1", PW)

st, o = user.call("GET", f"/accounts/{accts['ssh1']}/ssh-keys")
check(st == 200 and o["shell"] == "full" and o["username"] == "ssh1" and o["port"] == 22 and o["keys"] == [], "the SSH page shows how to connect", str(o))
st, r = user.call("POST", f"/accounts/{accts['ssh1']}/ssh-keys", {"name": "bad", "public_key": 'command="/bin/sh" ssh-ed25519 AAAA x'})
check(st == 400, "a key with options is refused", f"{st} {r}")

# A key made on the client, the usual way.
tmp = tempfile.mkdtemp()
subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "me@laptop", "-f", f"{tmp}/id"], check=True)
pub = open(f"{tmp}/id.pub").read().strip()
st, k = user.call("POST", f"/accounts/{accts['ssh1']}/ssh-keys", {"name": "laptop", "public_key": pub})
check(st == 202 and k["type"] == "ssh-ed25519" and k["fingerprint"].startswith("SHA256:"), "a public key is added", f"{st} {k}")
wait_job(k["job_id"])
fi = os.stat(keys_file("ssh1"))
di = os.stat("/home/ssh1/.ssh")
check(lines("ssh1") == [pub], "it is in the account's authorized_keys", str(lines("ssh1")))
check(pwd.getpwuid(fi.st_uid).pw_name == "ssh1" and stat.S_IMODE(fi.st_mode) == 0o600 and pwd.getpwuid(di.st_uid).pw_name == "ssh1" and stat.S_IMODE(di.st_mode) == 0o700,
      "the file and its folder belong to the account and nobody else reads them", f"{oct(fi.st_mode)} {oct(di.st_mode)}")
fp = subprocess.run(["ssh-keygen", "-lf", f"{tmp}/id.pub"], capture_output=True, text=True).stdout.split()[1]
check(fp == k["fingerprint"], "the fingerprint is the one ssh-keygen shows", f"{fp} {k['fingerprint']}")

# A key pair the panel makes.
st, g = user.call("POST", f"/accounts/{accts['ssh1']}/ssh-keys/generate", {"name": "panel", "passphrase": "a good passphrase"})
check(st == 202 and "BEGIN OPENSSH PRIVATE KEY" in g.get("private_key", ""), "the panel makes a key pair", f"{st}")
wait_job(g["job_id"])
open(f"{tmp}/gen", "w").write(g["private_key"])
os.chmod(f"{tmp}/gen", 0o600)
derived = subprocess.run(["ssh-keygen", "-y", "-P", "a good passphrase", "-f", f"{tmp}/gen"], capture_output=True, text=True).stdout.split()[:2]
check(len(lines("ssh1")) == 2 and lines("ssh1")[1].split()[:2] == derived, "its public key is on the server and the private key opens with the passphrase", str(derived))

# Where sshd runs, the key signs in.
if shutil.which("sshd") and subprocess.run(["systemctl", "is-active", "--quiet", "ssh"]).returncode == 0:
    r = subprocess.run(["ssh", "-i", f"{tmp}/id", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
                        "ssh1@127.0.0.1", "id -un"], capture_output=True, text=True, timeout=30)
    check(r.stdout.strip() == "ssh1", "the key signs in over SSH", r.stderr[-200:])
else:
    print("note: sshd is not running here; the login itself is not tried")

# Suspended: no keys on the server; back after.
st, r = api("POST", f"/accounts/{accts['ssh1']}/suspend", {"reason": "e2e"})
wait_job(r["job_id"])
check(lines("ssh1") == [], "a suspended account has no keys on the server", str(lines("ssh1")))
st, r = api("POST", f"/accounts/{accts['ssh1']}/unsuspend")
wait_job(r["job_id"])
check(len(lines("ssh1") or []) == 2, "they are back when it is reactivated", str(lines("ssh1")))
user.login("ssh1", PW)  # suspending ended the session

# A package without a shell: the keys are kept, not written.
user2 = Session()
user2.login("ssh2", PW)
st, k2 = user2.call("POST", f"/accounts/{accts['ssh2']}/ssh-keys", {"name": "laptop", "public_key": pub})
wait_job(k2["job_id"])
check(st == 202 and lines("ssh2") in (None, []), "without a shell the key is not on the server", str(lines("ssh2")))

# A link in place of ~/.ssh is not followed (as the account, it points at root's keys).
subprocess.run(["rm", "-rf", "/home/ssh1/.ssh"], check=True)
subprocess.run(["runuser", "-u", "ssh1", "--", "ln", "-s", "/root/.ssh", "/home/ssh1/.ssh"], check=True)
before = open("/root/.ssh/authorized_keys").read() if os.path.exists("/root/.ssh/authorized_keys") else None
st, d = user.call("DELETE", f"/ssh-keys/{k['id']}")
j = wait_job(d["job_id"]) if st == 202 else {}
after = open("/root/.ssh/authorized_keys").read() if os.path.exists("/root/.ssh/authorized_keys") else None
check(j.get("status") == "failed" and before == after, "a link in place of ~/.ssh is refused and root's keys are untouched", f"{j.get('status')} {j.get('error')}")
os.remove("/home/ssh1/.ssh")

st, r = user2.call("GET", f"/accounts/{accts['ssh1']}/ssh-keys")
check(st == 404, "another account cannot see the keys", f"{st}")
shutil.rmtree(tmp)
clean()
finish()
