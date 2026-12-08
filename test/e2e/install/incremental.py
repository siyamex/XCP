#!/usr/bin/env python3
"""End-to-end test of incremental backups (ADM-BAK-03, ADR-0098), run as root on a
server where XCP is installed: an incremental backup holds only the files changed
since its parent and a list of every path; it is browsed, restored from and
downloaded as the complete archive it makes up with its parent (a file that did not
change comes back from the complete one, a deleted file does not, a renamed one is
under its new name); the parent cannot be deleted while it is built on."""
import io, json, os, subprocess, tarfile, time, urllib.request

from xcpe2e import API, Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "incremental backup password 1234"
HOME = "/home/inc1"
DIR = "/var/backups/xcp/inc1"


def as_user(script):
    subprocess.run(["runuser", "-u", "inc1", "--", "sh", "-c", script], check=True)


def names_of(path):
    data = subprocess.run(["zstd", "-dc", path], capture_output=True, check=True).stdout
    return tarfile.open(fileobj=io.BytesIO(data)).getnames()


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "inc1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "inc1"})
        wait_job(t["job_id"])
st, orph = api("GET", "/server/backups")
for o in orph.get("items", []):
    if o["username"] == "inc1":
        api("DELETE", f"/backups/{o['id']}")
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "inc1", "domain": "inc1.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
acct = a["id"]
user = Session()
user.login("inc1", PW)


def wait_backup(bid):
    for _ in range(120):
        st, o = user.call("GET", f"/accounts/{acct}/backups")
        b = next(x for x in o["backups"] if x["id"] == bid)
        if b["status"] != "running":
            return b
        time.sleep(1)
    raise SystemExit("the backup did not finish")


as_user("mkdir -p ~/public_html/deep ~/docs; echo untouched > ~/public_html/untouched.txt; echo v1 > ~/public_html/a.txt; "
        "echo b1 > ~/public_html/b.txt; echo gone > ~/public_html/old.txt; echo deep > ~/public_html/deep/d.txt; head -c 300000 /dev/urandom > ~/docs/big.bin")
time.sleep(5)

st, r = user.call("POST", f"/accounts/{acct}/backups", {"incremental": True})
check(st == 409 and r.get("code") == "no_parent", "an incremental backup needs a complete one to build on", f"{st} {r}")
st, full = user.call("POST", f"/accounts/{acct}/backups", {})
full = wait_backup(full["id"])
check(full["status"] == "ok" and not full["incremental"], "a complete backup", str(full))

# Change the home after it: edit, add, delete, rename; the rest stays as it was.
time.sleep(3)
as_user("echo v2 > ~/public_html/a.txt; echo new > ~/public_html/new.txt; rm ~/public_html/old.txt; mv ~/public_html/b.txt ~/public_html/moved.txt")
st, inc = user.call("POST", f"/accounts/{acct}/backups", {"incremental": True})
check(st == 202 and inc["incremental"], "an incremental backup is started", f"{st} {inc}")
inc = wait_backup(inc["id"])
check(inc["status"] == "ok" and inc["incremental"] and inc["size"] < full["size"], "it is smaller than the complete one", f"{inc['size']} vs {full['size']}")
names = names_of(f"{DIR}/{inc['file']}")
check("incremental.json" in names and "homelist.txt" in names, "it says what it builds on and lists every path", str(names)[:300])
check("homedir/public_html/a.txt" in names and "homedir/public_html/new.txt" in names and "homedir/public_html/moved.txt" in names, "it holds the changed, new and renamed files")
check("homedir/public_html/untouched.txt" not in names and "homedir/docs/big.bin" not in names, "and not the ones that did not change", str([n for n in names if "homedir" in n]))

# Browsing shows the final state, with unchanged files from the complete backup.
st, l = user.call("GET", f"/backups/{inc['id']}/browse?path=public_html")
listed = {e["name"] for e in l["entries"]}
check(st == 200 and {"untouched.txt", "a.txt", "new.txt", "moved.txt", "deep"} <= listed and not ({"old.txt", "b.txt"} & listed), "browsing shows the state at that time", str(listed))
st, l = user.call("GET", f"/backups/{inc['id']}/browse?path=docs")
check("big.bin" in {e["name"] for e in l.get("entries", [])}, "with a file that only the complete backup holds")

# Restoring: an unchanged file and an edited one come back from the right archives.
as_user("rm ~/public_html/untouched.txt ~/docs/big.bin; echo scribble > ~/public_html/a.txt")
st, r = user.call("POST", f"/backups/{inc['id']}/restore-files", {"paths": ["public_html/untouched.txt", "docs/big.bin", "public_html/a.txt"], "overwrite": True})
check(st in (200, 202), "files are restored from the incremental backup", f"{st} {r}")
if "job_id" in r:
    wait_job(r["job_id"])
check(open(f"{HOME}/public_html/untouched.txt").read().strip() == "untouched" and open(f"{HOME}/public_html/a.txt").read().strip() == "v2"
      and os.path.getsize(f"{HOME}/docs/big.bin") == 300000, "an unchanged file comes from the complete backup and an edited one from the incremental", "")
check(not os.path.exists(f"{HOME}/public_html/old.txt"), "and a deleted file stays deleted")

# Download: the complete archive.
with user.opener.open(urllib.request.Request(API + f"/backups/{inc['id']}/download")) as resp:
    data = resp.read()
tarbytes = subprocess.run(["zstd", "-dc"], input=data, capture_output=True, check=True).stdout
tf = tarfile.open(fileobj=io.BytesIO(tarbytes))
got = tf.getnames()
check("homedir/public_html/untouched.txt" in got and "homedir/public_html/moved.txt" in got and "homedir/public_html/old.txt" not in got and "homedir/public_html/b.txt" not in got
      and "incremental.json" not in got and "homelist.txt" not in got, "the download is the complete archive of that time", str([n for n in got if "homedir/pub" in n]))
manifest = json.load(tf.extractfile("manifest.json"))
check("homedir/public_html/untouched.txt" in manifest["sha256"], "with a manifest that lists every file")

# Order of deletion.
st, r = user.call("DELETE", f"/backups/{full['id']}")
check(st == 409 and r.get("code") == "has_dependents", "the backup it builds on cannot be deleted first", f"{st} {r}")
st, _ = user.call("DELETE", f"/backups/{inc['id']}")
check(st == 204, "the incremental one is deleted", f"{st}")
check(not os.path.exists(f"{DIR}/.full/{inc['file']}"), "with its put-together copy")
st, _ = user.call("DELETE", f"/backups/{full['id']}")
check(st == 204, "then the complete one", f"{st}")

st, t = api("POST", f"/accounts/{acct}/terminate", {"confirm": "inc1"})
wait_job(t["job_id"])
st, orph = api("GET", "/server/backups")
for o in orph.get("items", []):
    if o["username"] == "inc1":
        api("DELETE", f"/backups/{o['id']}")
finish()
