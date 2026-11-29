#!/usr/bin/env python3
"""End-to-end test of the skeleton of new accounts (ADM-ACC-15), run as root
on a server where XCP is installed: the admin's skeleton reaches a new
account's home (owned by the account, its page served), a reseller's
replaces it for the reseller's customers, a bad archive is refused and
existing accounts do not change."""
import base64, io, os, pwd, stat, zipfile

from xcpe2e import Session, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "skeleton test password 1234"


def archive(files):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        for name, (body, mode) in files.items():
            info = zipfile.ZipInfo(name)
            info.external_attr = (stat.S_IFREG | mode) << 16
            z.writestr(info, body)
    return base64.b64encode(buf.getvalue()).decode()


def terminate(names):
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in names:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])


st, before = api("GET", "/skeleton")
terminate(("skc1", "skc2", "skc3"))
st, rs = api("GET", "/resellers")
if not any(r["username"] == "skr1" for r in rs["items"]):
    api("POST", "/resellers", {"username": "skr1", "password": PW, "email": "skr1@example.test",
                               "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
reseller = Session()
reseller.login("skr1", PW)

# An account made before any skeleton keeps the default page.
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "skc3", "domain": "skc3.xcp.test", "package_id": default, "password": PW})
wait_job(a["job_id"])

st, r = api("PUT", "/skeleton", {"data": archive({"tmp/x": ("x", 0o644)})})
check(st == 400, "a skeleton writing into tmp is refused", f"{st} {r}")
st, r = api("PUT", "/skeleton", {"data": base64.b64encode(b"not an archive").decode()})
check(st == 400, "so is something that is not an archive", f"{st} {r}")
st, v = api("PUT", "/skeleton", {"data": archive({
    "public_html/index.html": ("<h1>ADMIN SKELETON</h1>", 0o644),
    "bin/hello.sh": ("#!/bin/sh\necho hello\n", 0o755),
    "README.txt": ("welcome", 0o600),
})})
check(st == 200 and v["own"] and v["files"] == 3, "the admin uploads a skeleton", f"{st} {v}")
st, v = reseller.call("GET", "/skeleton")
check(st == 200 and v["inherited"] and not v["own"] and v["files"] == 3, "the reseller sees the admin's applies", str(v))

st, a = api("POST", "/accounts", {"username": "skc1", "domain": "skc1.xcp.test", "package_id": default, "password": PW})
j = wait_job(a["job_id"])
check(j["status"] == "succeeded", "an account is created with it", str(j)[:300])
st, body = site("skc1.xcp.test")
check(st == 200 and "ADMIN SKELETON" in body, "its site serves the skeleton's page", f"{st} {body[:120]}")
u = pwd.getpwnam("skc1")
for p, mode in (("public_html/index.html", 0o644), ("bin/hello.sh", 0o755), ("README.txt", 0o644), ("bin", 0o755)):
    fi = os.lstat(f"/home/skc1/{p}")
    check(fi.st_uid == u.pw_uid and stat.S_IMODE(fi.st_mode) == mode, f"{p} belongs to the account, mode {oct(mode)}", f"uid {fi.st_uid} mode {oct(stat.S_IMODE(fi.st_mode))}")
fi = os.lstat("/home/skc1/public_html")
check(stat.S_IMODE(fi.st_mode) == 0o750, "public_html keeps its mode", oct(stat.S_IMODE(fi.st_mode)))
st, body = site("skc3.xcp.test")
check("ADMIN SKELETON" not in body, "an older account does not change", body[:120])

# The reseller's own replaces the admin's for its customers.
st, v = reseller.call("PUT", "/skeleton", {"data": archive({"public_html/index.html": ("<h1>RESELLER SKELETON</h1>", 0o644)})})
check(st == 200 and v["own"] and not v["inherited"], "the reseller uploads its own", f"{st} {v}")
st, fl = reseller.call("GET", "/feature-lists")
st, rp = reseller.call("GET", "/packages")
rpkg = next((p for p in rp["items"] if p["name"] == "Skel"), None)
if not rpkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, rpkg = reseller.call("POST", "/packages", {"name": "Skel", "feature_list_id": fl["items"][0]["id"], "limits": limits})
st, a = reseller.call("POST", "/accounts", {"username": "skc2", "domain": "skc2.xcp.test", "package_id": rpkg["id"], "password": PW})
wait_job(a["job_id"])
st, body = site("skc2.xcp.test")
check("RESELLER SKELETON" in body, "the reseller's customer gets the reseller's", body[:120])
check(not os.path.exists("/home/skc2/bin"), "and not the admin's files")
st, _ = Session().call("GET", "/skeleton")
check(st == 401, "signed out, nothing", f"{st}")

# Clean up: the reseller's and (unless it had one) the admin's.
st, _ = reseller.call("DELETE", "/skeleton")
check(st == 204, "the reseller removes its own", f"{st}")
if not before["own"]:
    st, _ = api("DELETE", "/skeleton")
    st, v = api("GET", "/skeleton")
    check(not v["own"] and v["files"] == 0, "the admin removes it", str(v))
terminate(("skc1", "skc2", "skc3"))
finish()
