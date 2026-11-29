#!/usr/bin/env python3
"""End-to-end test of root's SSH keys and password (ADM-SRV-07), run as root
on a server where XCP is installed. Root's password hash and authorized_keys
are put back as they were."""
import crypt, os, subprocess, tempfile

from xcpe2e import ADMIN_PASSWORD, admin, check, finish

admin_session = admin()
api = admin_session.call
KEYS = "/root/.ssh/authorized_keys"


def shadow_hash():
    for l in open("/etc/shadow"):
        if l.startswith("root:"):
            return l.split(":")[1]
    return ""


def keygen(comment):
    d = tempfile.mkdtemp()
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", d + "/k"], check=True)
    pub = open(d + "/k.pub").read().strip()
    fp = subprocess.run(["ssh-keygen", "-lf", d + "/k.pub"], capture_output=True, text=True).stdout.split()[1]
    return pub, fp


old_hash = shadow_hash()
old_keys = open(KEYS).read() if os.path.exists(KEYS) else None
pub, fp = keygen("e2e-root-key")
try:
    # Something added outside the panel stays.
    os.makedirs("/root/.ssh", mode=0o700, exist_ok=True)
    other, other_fp = keygen("from-the-image")
    with open(KEYS, "a") as f:
        f.write("# added by hand\n" + other + "\n")

    st, r = api("GET", "/server/root/keys")
    check(st == 200 and any(k["fingerprint"] == other_fp for k in r["items"]), "root's keys are listed, also those added by hand", str(r)[:300])

    # A fresh session counts as confirmed; an old one must confirm first.
    st, r = api("POST", "/server/root/keys", {"key": pub})
    check(st == 200 and any(k["fingerprint"] == fp and k["comment"] == "e2e-root-key" for k in r["items"]), "the admin adds a key", f"{st} {str(r)[:300]}")
    content = open(KEYS).read()
    check("# added by hand" in content and other in content and pub in content, "the other lines are kept", content)
    check(oct(os.stat(KEYS).st_mode & 0o777) == "0o600" and oct(os.stat("/root/.ssh").st_mode & 0o777) == "0o700", "the file is root's only")
    st, r = api("POST", "/server/root/keys", {"key": 'command="/bin/sh" ' + pub})
    check(st == 400, "a key with options is refused", f"{st}")

    st, r = api("PUT", "/server/root/password", {"password": "short"})
    check(st == 400, "a short root password is refused", f"{st}")
    st, r = api("PUT", "/server/root/password", {"password": "a long e2e root password:x"})
    check(st == 400, "so is one with a colon", f"{st}")
    new = "a long e2e root password 42"
    st, r = api("PUT", "/server/root/password", {"password": new})
    check(st == 204, "the admin sets root's password", f"{st} {r}")
    h = shadow_hash()
    check(h != old_hash and crypt.crypt(new, h) == h, "root's password is the new one", h[:12])

    st, r = api("POST", "/server/root/keys/remove", {"fingerprint": fp})
    check(st == 200 and not any(k["fingerprint"] == fp for k in r["items"]) and any(k["fingerprint"] == other_fp for k in r["items"]), "the admin removes the key, the other stays", f"{st} {str(r)[:300]}")
    st, a = api("GET", "/audit?action=server.root&limit=10")
    acts = [e["action"] for e in a["items"]]
    check({"server.root_key_add", "server.root_key_remove", "server.root_password"} <= set(acts), "all three are audited", str(acts))
    check(new not in str(a), "without the password")

    # An API token never passes the confirmation.
    st, tok = api("POST", "/me/tokens", {"name": "rootaccess e2e", "scope": "write", "password": ADMIN_PASSWORD})
    if st == 201:
        import json, urllib.request
        from xcpe2e import API, _ctx
        req = urllib.request.Request(API + "/server/root/password", data=json.dumps({"password": new}).encode(), method="PUT",
                                     headers={"Authorization": "Bearer " + tok["secret"], "Content-Type": "application/json"})
        try:
            code = urllib.request.urlopen(req, context=_ctx).status
        except urllib.error.HTTPError as e:
            code = e.code
        check(code == 403, "an API token cannot change root's password", f"{code}")
        api("DELETE", f"/me/tokens/{tok['id']}")
    else:
        check(False, "an API token for the test", f"{st} {tok}")
finally:
    subprocess.run(["usermod", "-p", old_hash, "root"], check=True)
    if old_keys is None:
        os.remove(KEYS)
    else:
        with open(KEYS, "w") as f:
            f.write(old_keys)
check(shadow_hash() == old_hash, "root's password is as before")
finish()
