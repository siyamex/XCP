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
        if a["username"] in ("ssh1", "ssh2", "ssh3"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("SSH full", "SSH none", "SSH jailed"):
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
for shell in ("full", "none", "jailed"):
    limits = dict(base["limits"], shell=shell)
    st, p = api("POST", "/packages", {"name": f"SSH {shell}", "feature_list_id": fl["id"], "limits": limits})
    check(st in (200, 201), f"a package with shell {shell}", f"{st} {p}")
    pkgs[shell] = p["id"]

accts = {}
for user, shell in (("ssh1", "full"), ("ssh2", "none"), ("ssh3", "jailed")):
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

# The jailed shell (ADR-0041): its login shell starts bash in a bubblewrap sandbox.
shells = {u: subprocess.run(["getent", "passwd", u], capture_output=True, text=True).stdout.strip().split(":")[-1] for u in ("ssh1", "ssh2", "ssh3")}
check(shells == {"ssh1": "/bin/bash", "ssh2": "/usr/sbin/nologin", "ssh3": "/usr/sbin/xcp-jailsh"}, "each account gets its package's shell", str(shells))
check(stat.S_IMODE(os.stat("/usr/sbin/xcp-jailsh").st_mode) == 0o755 and os.stat("/usr/sbin/xcp-jailsh").st_uid == 0, "the jail shell belongs to root")
probe = subprocess.run(["runuser", "-u", "ssh3", "--", "/usr/bin/bwrap", "--ro-bind", "/", "/", "--unshare-pid", "--proc", "/proc", "true"], capture_output=True, text=True)
if probe.returncode != 0:
    print("note: bubblewrap cannot make namespaces here (" + probe.stderr.strip()[:120] + "); the jail itself is not tried")
else:
    # As sshd runs a command: the user's login shell with -c.
    script = 'echo "$(id -un)|$HOME|$(ls /home)|$(wc -l < /etc/passwd)|$(test -e /etc/shadow && echo shadow || echo no-shadow)"; touch /usr/x 2>/dev/null && echo usr-writable || echo usr-ro; ps ax | wc -l; touch ~/jailed.txt && echo home-ok; php -r "echo PHP_VERSION;"'
    r = subprocess.run(["runuser", "-l", "ssh3", "-c", script], capture_output=True, text=True, timeout=60)
    out = r.stdout.split(chr(10))
    check(out[0] == "ssh3|/home/ssh3|ssh3|3|no-shadow", "in the jail it sees its own home only, a short passwd and no shadow", r.stdout + r.stderr)
    check(out[1] == "usr-ro" and int(out[2].strip()) < 8 and out[3] == "home-ok" and out[4].startswith("8."), "the system is read-only, other processes are hidden, home and PHP work", r.stdout)
    check(os.stat("/home/ssh3/jailed.txt").st_uid == pwd.getpwnam("ssh3").pw_uid, "files made in the jail belong to the account")
    r = subprocess.run(["runuser", "-l", "ssh3", "-c", "cat /home/ssh1/.ssh/authorized_keys; ls /home/ssh1"], capture_output=True, text=True, timeout=30)
    check(r.returncode != 0 and "ssh-ed25519" not in r.stdout, "another account's home is not there", r.stdout + r.stderr)

st, r = user2.call("GET", f"/accounts/{accts['ssh1']}/ssh-keys")
check(st == 404, "another account cannot see the keys", f"{st}")
shutil.rmtree(tmp)
clean()
finish()
