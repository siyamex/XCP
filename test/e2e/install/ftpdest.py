#!/usr/bin/env python3
"""End-to-end test of FTP backup destinations (ADM-BAK-02, ADR-0052), run as
root on a server where XCP is installed: an FTPS-only login of this server's
own Pure-FTPd serves as the destination (through rclone); a wrong password
is refused with the server's reason; a backup is copied there, listed,
fetched back, and the schedule's copies use it. Google Drive and Dropbox use
the same path with a token instead of a password."""
import os, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "ftpdest test password 1234"
FPW = "ftp destination password 99"

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("fdst", "fsrc"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, ds = api("GET", "/server/backup-destinations")
for d in ds["items"]:
    if d["name"].startswith("E2E FTP"):
        api("DELETE", f"/server/backup-destinations/{d['id']}")
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
ids = {}
for n in ("fdst", "fsrc"):
    st, a = api("POST", "/accounts", {"username": n, "domain": n + ".xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    ids[n] = a["id"]

# The destination: an FTPS-only login of the account fdst, in its folder "offsite".
dst = Session()
dst.login("fdst", PW)
st, o = dst.call("GET", f"/accounts/{ids['fdst']}/ftp")
dom = o["domains"][0]["id"] if "domains" in o else None
st, login = dst.call("POST", f"/accounts/{ids['fdst']}/ftp", {"domain_id": dom, "name": "store", "password": FPW, "folder": "offsite", "quota_mb": 0, "require_tls": True})
check(st == 202, "an FTPS-only login for the destination", f"{st} {login}")
wait_job(login["job_id"])
user = login["login"]

base = {"name": "E2E FTP", "kind": "ftp", "host": "127.0.0.1", "port": 21, "user": user, "path": "xcp", "use_tls": True, "skip_verify": True}
st, r = api("POST", "/server/backup-destinations", dict(base, password="a wrong password"))
check(st == 400 and ("530" in str(r) or "ogin" in str(r)), "a wrong password is refused with the server's reason", f"{st} {str(r)[:300]}")
st, r = api("POST", "/server/backup-destinations", dict(base, password=FPW, use_tls=False))
check(st == 400, "plain FTP is refused by an FTPS-only login", f"{st} {str(r)[:200]}")
st, d = api("POST", "/server/backup-destinations", dict(base, password=FPW))
check(st == 201 and d["kind"] == "ftp" and d["has_password"] and d["port"] == 21, "the FTPS destination is tested and saved", f"{st} {d}")
dest = d["id"]

# A backup of fsrc goes there.
st, b = api("POST", f"/accounts/{ids['fsrc']}/backups")
wait_job(b["job_id"])
st, o = api("GET", f"/accounts/{ids['fsrc']}/backups")
bk = next(x for x in o["backups"] if x["id"] == b["id"])
st, up = api("POST", f"/backups/{bk['id']}/upload", {"destination_id": dest})
j = wait_job(up["job_id"])
check(j["status"] == "succeeded", "the backup is copied over FTPS", str(j)[:400])
landed = f"/home/fdst/offsite/xcp/fsrc/{bk['file']}"
check(os.path.exists(landed) and os.path.getsize(landed) == bk["size"], "it is in the FTP folder, whole", landed)
st, files = api("GET", f"/server/backup-destinations/{dest}/files")
check(st == 200 and any(f["username"] == "fsrc" and f["file"] == bk["file"] and f["size"] == bk["size"] for f in files["items"]), "the destination lists it", str(files)[:300])
st, o = api("GET", f"/accounts/{ids['fsrc']}/backups")
copies = next(x for x in o["backups"] if x["id"] == b["id"]).get("remote", [])
check(any(c["destination"] == "E2E FTP" and c["status"] == "ok" for c in copies), "the backup shows the copy", str(copies))

# Fetched back after the local file is gone.
st, _ = api("DELETE", f"/backups/{bk['id']}")
st, f = api("POST", f"/server/backup-destinations/{dest}/fetch", {"username": "fsrc", "file": bk["file"]})
j = wait_job(f["job_id"])
check(j["status"] == "succeeded" and os.path.getsize(f"/var/backups/xcp/fsrc/{bk['file']}") == bk["size"], "fetched back from FTP", str(j)[:300])
st, t = api("POST", f"/server/backup-destinations/{dest}/test")
check(st == 204 or st == 200, "the test button works", f"{st}")

# Clean up.
st, _ = api("DELETE", f"/server/backup-destinations/{dest}")
for n in ("fdst", "fsrc"):
    st, t = api("POST", f"/accounts/{ids[n]}/terminate", {"confirm": n})
    wait_job(t["job_id"])
st, orphans = api("GET", "/server/backups")
for ob in orphans["items"]:
    if ob["username"] in ("fdst", "fsrc"):
        api("DELETE", f"/backups/{ob['id']}")
finish()
