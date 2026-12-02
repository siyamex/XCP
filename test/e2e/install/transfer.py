#!/usr/bin/env python3
"""End-to-end test of transferring an account from a cPanel server over SSH
(ADM-MIG-04, ADR-0063), run as root on a server where XCP is installed. This
server plays the old cPanel server too: a /scripts/pkgacct that writes a
cpmove archive and a /var/cpanel/users entry, reached over SSH as root with
the key XCP makes. The first test pins the host key (the fingerprint is the
server's own), the account is listed, transferred and imported, its site
answers from its database, and the source is cleaned up."""
import glob, hashlib, os, shutil, subprocess, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
USER, DOMAIN = "trold", "trold.xcp.test"
DBPW = "transfer db password 1"
AUTH = "/root/.ssh/authorized_keys"
made_scripts = not os.path.exists("/scripts")
made_cpanel = not os.path.exists("/var/cpanel")


def native(pw):
    return "*" + hashlib.sha1(hashlib.sha1(pw.encode()).digest()).hexdigest().upper()


PKGACCT = r'''#!/usr/bin/env python3
# A stand-in for cPanel's pkgacct, for XCP's transfer test.
import io, sys, tarfile, time
user, dest = sys.argv[1], sys.argv[2]
def add(t, name, data):
    b = data.encode() if isinstance(data, str) else data
    ti = tarfile.TarInfo(name); ti.size, ti.mode, ti.mtime = len(b), 0o644, int(time.time())
    t.addfile(ti, io.BytesIO(b))
home = io.BytesIO()
with tarfile.open(fileobj=home, mode="w") as h:
    add(h, "public_html/index.php", "<?php $d = new PDO('mysql:host=localhost;dbname=trold_shop', 'trold_app', 'DBPW'); echo 'moved ' . $d->query('SELECT v FROM t')->fetchColumn();")
top = "cpmove-%s/" % user
with tarfile.open("%s/cpmove-%s.tar.gz" % (dest, user), "w:gz") as t:
    add(t, top + "cp/" + user, "DNS=DOMAIN\nPLAN=default\n")
    add(t, top + "userdata/main", "---\nmain_domain: DOMAIN\n")
    add(t, top + "mysql.sql", "GRANT USAGE ON *.* TO 'trold_app'@'localhost' IDENTIFIED BY PASSWORD 'HASH';\nGRANT ALL PRIVILEGES ON `trold\\_shop`.* TO 'trold_app'@'localhost';\n")
    add(t, top + "mysql/trold_shop.sql", "CREATE TABLE t (v varchar(20));\nINSERT INTO t VALUES ('over-ssh');\n")
    add(t, top + "homedir.tar", home.getvalue())
'''.replace("DBPW", DBPW).replace("DOMAIN", DOMAIN).replace("HASH", native(DBPW))

# Clean up an earlier run, then play the cPanel server.
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == USER:
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
        wait_job(t["job_id"])
st, srcs = api("GET", "/transfers/sources")
for s in srcs["items"]:
    if s["name"] == "e2e-cpanel":
        api("DELETE", f"/transfers/sources/{s['id']}")
os.makedirs("/scripts", exist_ok=True)
with open("/scripts/pkgacct", "w") as f:
    f.write(PKGACCT)
os.chmod("/scripts/pkgacct", 0o755)
os.makedirs("/var/cpanel/users", exist_ok=True)
with open(f"/var/cpanel/users/{USER}", "w") as f:
    f.write(f"USER={USER}\nDNS={DOMAIN}\nPLAN=default\n")

# An sshd of the test's own on 127.0.0.1:2222: root with a key only.
if not shutil.which("sshd") and not os.path.exists("/usr/sbin/sshd"):
    subprocess.run(["apt-get", "install", "-y", "-q", "openssh-server"], env=dict(os.environ, DEBIAN_FRONTEND="noninteractive"), capture_output=True)
subprocess.run(["systemctl", "disable", "--now", "ssh.socket", "ssh.service"], capture_output=True)
subprocess.run(["ssh-keygen", "-A"], capture_output=True)
os.makedirs("/run/sshd", exist_ok=True)
with open("/tmp/xcp-e2e-sshd.conf", "w") as f:
    f.write("Port 2222\nListenAddress 127.0.0.1\nPermitRootLogin prohibit-password\nPasswordAuthentication no\n"
            "PidFile /tmp/xcp-e2e-sshd.pid\nAuthorizedKeysFile .ssh/authorized_keys\n"
            "HostKey /etc/ssh/ssh_host_ed25519_key\nHostKey /etc/ssh/ssh_host_ecdsa_key\nHostKey /etc/ssh/ssh_host_rsa_key\n")
r = subprocess.run(["/usr/sbin/sshd", "-f", "/tmp/xcp-e2e-sshd.conf"], capture_output=True, text=True)
check(r.returncode == 0, "the test's sshd starts", r.stderr)
time.sleep(1)

st, src = api("POST", "/transfers/sources", {"name": "e2e-cpanel", "host": "127.0.0.1", "port": 2222})
check(st == 201 and src["public_key"].startswith("ssh-ed25519 ") and src["fingerprint"] == "", "a source is added with a key of its own", f"{st} {src}")
st, r = api("POST", "/transfers", {"source_id": src["id"], "package_id": "x", "password": "new password 12345", "accounts": [{"user": USER}]})
check(st == 409, "no transfer before the source is tested", f"{st} {r}")
os.makedirs("/root/.ssh", mode=0o700, exist_ok=True)
with open(AUTH, "a") as f:
    f.write(src["public_key"] + "\n")
os.chmod(AUTH, 0o600)
try:
    st, res = api("POST", f"/transfers/sources/{src['id']}/test")
    fps = " ".join(subprocess.run(["ssh-keygen", "-lf", p], capture_output=True, text=True).stdout for p in glob.glob("/etc/ssh/ssh_host_*_key.pub"))
    check(st == 200 and res["pinned"] and res["fingerprint"] in fps, "the first test pins the server's own host key", f"{st} {res}")
    check(res.get("panel") == "cpanel" and {"user": USER, "domain": DOMAIN, "plan": "default"} in res.get("accounts", []), "the accounts are listed", str(res))
    st, res2 = api("POST", f"/transfers/sources/{src['id']}/test")
    check(st == 200 and not res2["pinned"], "a second test finds the same host key")

    st, pk = api("GET", "/packages")
    default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, r = api("POST", "/transfers", {"source_id": src["id"], "package_id": default, "password": "new password 12345", "accounts": [{"user": USER}]})
    check(st == 202 and len(r["items"]) == 1, "the transfer starts", f"{st} {r}")
    job = wait_job(r["items"][0]["job_id"])
    st, ts = api("GET", "/transfers")
    tr = next(x for x in ts["items"] if x["id"] == r["items"][0]["id"])
    check(job["status"] == "succeeded" and tr["status"] == "ok" and tr["import_id"], "the archive is copied and the import started", f"{job.get('error')} {tr['log']}")
    imp = {}
    for _ in range(300):
        st, imp = api("GET", f"/imports/{tr['import_id']}")
        if imp["status"] != "running":
            break
        time.sleep(1)
    check(imp.get("status") == "ok", "the import finishes", str(imp.get("log", [])[-4:]))
    page = ""
    for _ in range(60):
        page = subprocess.run(["curl", "-s", "-m", "10", "--resolve", f"{DOMAIN}:80:127.0.0.1", f"http://{DOMAIN}/"], capture_output=True, text=True).stdout
        if page.startswith("moved"):
            break
        time.sleep(1)
    check(page == "moved over-ssh", "the transferred site answers from its database", page[:200])
    check(not glob.glob("/root/xcp-transfer-*"), "the source is cleaned up")
finally:
    if os.path.exists("/tmp/xcp-e2e-sshd.pid"):
        subprocess.run(["kill", open("/tmp/xcp-e2e-sshd.pid").read().strip()])
    lines = [l for l in open(AUTH).read().splitlines() if l.strip() != src["public_key"]]
    with open(AUTH, "w") as f:
        f.write("\n".join(lines) + ("\n" if lines else ""))
    if made_scripts:
        subprocess.run(["rm", "-rf", "/scripts"])
    else:
        os.remove("/scripts/pkgacct")
    if made_cpanel:
        subprocess.run(["rm", "-rf", "/var/cpanel"])

st, accts = api("GET", "/accounts")
for a in accts["items"]:
    if a["username"] == USER:
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
        wait_job(t["job_id"])
for f in glob.glob(f"/var/backups/xcp-import/cpmove-{USER}-*.tar.gz"):
    os.remove(f)
api("DELETE", f"/transfers/sources/{src['id']}")
finish()
