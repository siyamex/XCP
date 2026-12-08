#!/usr/bin/env python3
"""End-to-end test of the admin's hooks and pre-hooks (ADR-0094), run as root on a
server where XCP is installed: a pre-hook can stop an account being made,
suspended or terminated with its reason shown to the caller; a post-hook runs
afterwards with the details; neither sees a password; a program that others can
write, a program that is not executable and one that hangs are handled; the list
shows what was found; only admins see it."""
import json, os, shutil, stat, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "hooks test password 1234"
ROOT = "/etc/xcp/hooks"
PRE_LOG, POST_LOG = "/var/log/xcp-hook-test-pre.log", "/var/log/xcp-hook-test-post.log"


def put(event, phase, name, body, mode=0o755):
    d = f"{ROOT}/{event}.{phase}.d"
    os.makedirs(d, mode=0o755, exist_ok=True)
    os.chmod(d, 0o755)
    p = f"{d}/{name}"
    with open(p, "w") as f:
        f.write("#!/bin/sh\n" + body + "\n")
    os.chmod(p, mode)
    return p


def clean():
    shutil.rmtree(ROOT, ignore_errors=True)
    for f in (PRE_LOG, POST_LOG, PRE_LOG + ".tmp", PRE_LOG + ".suspend", PRE_LOG + ".term"):
        if os.path.exists(f):
            os.remove(f)
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("hk"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            if st == 202:
                wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("hk"):
            api("DELETE", f"/backups/{o['id']}")


def make(name):
    return api("POST", "/accounts", {"username": name, "domain": name + ".xcp.test", "package_id": pkg, "password": PW})


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]

# Nothing installed: nothing is stopped.
st, o = api("GET", "/server/hooks")
check(st == 200 and o["dir"] == ROOT and "account.create" in o["events"] and o["items"] == [], "no hooks are found at first", f"{st} {o}")

# A pre-hook that stops names starting with hkblock, and logs what it is told.
put("account.create", "pre", "10-billing", f"""cat > {PRE_LOG}.tmp
cat {PRE_LOG}.tmp >> {PRE_LOG}
if grep -q '"username":"hkblock' {PRE_LOG}.tmp; then echo "billing: no credit left for this customer"; echo "second line"; exit 3; fi
exit 0""")
st, r = make("hkblock1")
check(st == 409 and r.get("code") == "blocked_by_hook" and "no credit left for this customer" in r.get("detail", ""), "a pre-hook stops an account being made, with its reason", f"{st} {r}")
check("second line" not in r.get("detail", ""), "only its first line is shown")
st, ex = api("GET", "/accounts?search=hkblock1")
check(ex["items"] == [], "and the account was not made", str(ex))
st, au = api("GET", "/audit?limit=50")
check(any(e["action"] == "hook.blocked" for e in au["items"]), "the refusal is in the audit log", str([e["action"] for e in au["items"]][:6]))

# A post-hook runs afterwards with the details.
put("account.create", "post", "10-log", f"cat >> {POST_LOG}")
st, a = make("hkok1")
check(st == 202, "an account the pre-hook lets through is made", f"{st} {a}")
wait_job(a["job_id"])
seen = open(PRE_LOG).read()
check('"username":"hkok1"' in seen and '"event":"account.create"' in seen and '"actor":"' in seen, "the pre-hook was told who and what", seen[:300])
check(PW not in seen and "password" not in seen.lower(), "and not the password")
for _ in range(60):
    if os.path.exists(POST_LOG) and "hkok1" in open(POST_LOG).read():
        break
    time.sleep(1)
post = open(POST_LOG).read() if os.path.exists(POST_LOG) else ""
check('"username":"hkok1"' in post and a["id"] in post and '"phase":"post"' in post, "the post-hook ran afterwards with the account's id", post[:300])
check(PW not in post, "and was not told the password either")

# What does not run: not executable, hidden, an editor's backup.
put("account.create", "pre", "20-notes", "echo should not run; exit 1", mode=0o644)
put("account.create", "pre", ".hidden", "exit 1")
put("account.create", "pre", "30-old~", "exit 1")
st, b = make("hkok2")
check(st == 202, "a note, a hidden file and a backup are not run", f"{st} {b}")
wait_job(b["job_id"])

# A program others can write is not trusted, and a pre-hook that cannot be trusted stops the action.
p = f"{ROOT}/account.create.pre.d/10-billing"
os.chmod(p, 0o777)
st, r = make("hkok3")
check(st == 409 and "written by others" in r.get("detail", ""), "a program others can write stops the action instead of being skipped", f"{st} {r}")
st, o = api("GET", "/server/hooks")
bad = [i for i in o["items"] if i["name"] == "10-billing" and i["problem"]]
check(len(bad) == 1, "the list says why it will not run", str(o["items"]))
os.chmod(p, 0o755)
d = f"{ROOT}/account.create.pre.d"
os.chmod(d, 0o777)
st, r = make("hkok3")
check(st == 409 and "folder" in r.get("detail", ""), "so does a folder others can write", f"{st} {r}")
os.chmod(d, 0o755)

# Suspend and terminate ask first; no output still gives a reason.
put("account.suspend", "pre", "10-deny", "exit 1")
st, r = api("POST", f"/accounts/{a['id']}/suspend", {"reason": "late payment"})
check(st == 409 and r.get("code") == "blocked_by_hook" and "10-deny refused it (exit 1)" in r.get("detail", ""), "a pre-hook stops a suspension", f"{st} {r}")
st, g = api("GET", f"/accounts/{a['id']}")
check(g["status"] == "active", "the account stays active", g["status"])
os.remove(f"{ROOT}/account.suspend.pre.d/10-deny")
put("account.suspend", "pre", "10-ok", f"cat > {PRE_LOG}.suspend; exit 0")
st, r = api("POST", f"/accounts/{a['id']}/suspend", {"reason": "late payment"})
check(st == 202, "without it the suspension goes through", f"{st} {r}")
wait_job(r["job_id"])
check('"reason":"late payment"' in open(f"{PRE_LOG}.suspend").read(), "and the hook was told the reason")
st, r = api("POST", f"/accounts/{a['id']}/unsuspend")
wait_job(r["job_id"])

# A wrong confirmation is not an attempt: the terminate hook is not asked.
put("account.terminate", "pre", "10-keep", f"echo asked >> {PRE_LOG}.term; echo this customer has an open invoice; exit 1")
st, r = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "nope"})
check(st == 400 and not os.path.exists(f"{PRE_LOG}.term"), "a wrong confirmation does not reach the hook", f"{st} {r}")
st, r = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "hkok1"})
check(st == 409 and "open invoice" in r.get("detail", ""), "a pre-hook stops termination", f"{st} {r}")
shutil.rmtree(f"{ROOT}/account.terminate.pre.d")

# A program that hangs stops the action after the limit and leaves nothing running.
put("account.create", "pre", "05-hang", "sleep 300")
t0 = time.time()
st, r = make("hkok4")
took = time.time() - t0
check(st == 409 and "did not finish in time" in r.get("detail", "") and 8 < took < 30, "a hanging pre-hook stops it after about ten seconds", f"{st} {r} {took:.1f}s")
os.remove(f"{ROOT}/account.create.pre.d/05-hang")
time.sleep(1)
check(os.system("pgrep -f '[s]leep 300' >/dev/null") != 0, "and no process of it is left")

# Only admins see the list.
cust = Session()
cust.login("hkok1", PW)
st, _ = cust.call("GET", "/server/hooks")
check(st == 403, "a customer cannot list hooks", f"{st}")

clean()
finish()
