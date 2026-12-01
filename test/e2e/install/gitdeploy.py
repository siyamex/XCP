#!/usr/bin/env python3
"""End-to-end test of Git deployment (USR-APP-06), run as root on a server
where XCP is installed: a repository in the account's home is cloned by the
panel, deployed (its .xcp.yml copies a page into public_html, which then
answers), deployed again by a signed GitHub webhook after a new commit; a bad
signature, a failing command, an empty repository and customers without the
feature are handled."""
import hashlib, hmac, json, os, subprocess, time, urllib.error, urllib.request

from xcpe2e import Session, _ctx, admin, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "git deploy test password 1234"
USER = "gitd1"


def as_u(*args, cwd=None):
    r = subprocess.run(["runuser", "-u", USER, "--", *args], capture_output=True, text=True, cwd=cwd, timeout=60)
    if r.returncode != 0:
        print("NOTE", args, r.stderr.strip())
    return r


def commit(text, deploy):
    work = f"/home/{USER}/work"
    with open("/tmp/xcp-gitd-index", "w") as f:
        f.write(text)
    as_u("cp", "/tmp/xcp-gitd-index", f"{work}/index.html")
    with open("/tmp/xcp-gitd-yml", "w") as f:
        f.write("deploy:\n" + "".join(f"  - {c}\n" for c in deploy))
    as_u("cp", "/tmp/xcp-gitd-yml", f"{work}/.xcp.yml")
    as_u("git", "-C", work, "add", "-A")
    as_u("git", "-C", work, "-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", text)
    as_u("git", "-C", work, "push", "-q", "origin", "main")


def hook(repo_id, secret, body, sig=None):
    data = json.dumps(body).encode()
    mac = "sha256=" + hmac.new(secret.encode(), data, hashlib.sha256).hexdigest()
    req = urllib.request.Request(f"https://127.0.0.1:2443/api/v1/hooks/git/{repo_id}", data=data, method="POST",
                                 headers={"Content-Type": "application/json", "X-GitHub-Event": "push", "X-Hub-Signature-256": sig or mac})
    try:
        with urllib.request.urlopen(req, context=_ctx, timeout=10) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode()


def repo(sess, acct, name):
    st, r = sess.call("GET", f"/accounts/{acct}/git")
    return next((x for x in r["items"] if x["name"] == name), {})


def until(cond, timeout=60):
    end = time.time() + timeout
    while time.time() < end:
        if cond():
            return True
        time.sleep(1)
    return False


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in (USER, "gitd2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, fls = api("GET", "/feature-lists")
base = fls["items"][0]
found = next((x for x in fls["items"] if x["name"] == "Git deploy"), None)
body = {"name": "Git deploy", "features": sorted(set(base["features"]) | {"git"})}
st, fl = api("PUT", f"/feature-lists/{found['id']}", body) if found else api("POST", "/feature-lists", body)
st, pk = api("GET", "/packages")
old = next((p for p in pk["items"] if p["name"] == "Git deploy"), None)
if old:
    api("DELETE", f"/packages/{old['id']}")
limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
st, p = api("POST", "/packages", {"name": "Git deploy", "feature_list_id": fl["id"], "limits": limits})
st, a = api("POST", "/accounts", {"username": USER, "domain": f"{USER}.xcp.test", "package_id": p["id"], "password": PW})
wait_job(a["job_id"])
acct = a["id"]
found = next((x for x in fls["items"] if x["name"] == "No git"), None)
body = {"name": "No git", "features": sorted(set(base["features"]) - {"git"})}
st, fl2 = api("PUT", f"/feature-lists/{found['id']}", body) if found else api("POST", "/feature-lists", body)
old = next((x for x in pk["items"] if x["name"] == "No git"), None)
if old:
    api("DELETE", f"/packages/{old['id']}")
st, p2 = api("POST", "/packages", {"name": "No git", "feature_list_id": fl2["id"], "limits": limits})
st, a2 = api("POST", "/accounts", {"username": "gitd2", "domain": "gitd2.xcp.test", "package_id": p2["id"], "password": PW})
wait_job(a2["job_id"])
u = Session()
u.login(USER, PW)
u2 = Session()
u2.login("gitd2", PW)
st, _ = u2.call("GET", f"/accounts/{a2['id']}/git")
check(st == 403, "without the git feature: refused", f"{st}")

# The source: a bare repository in the home, and a working copy that pushes to it.
as_u("git", "init", "-q", "--bare", "-b", "main", f"/home/{USER}/src/site.git")
as_u("git", "clone", "-q", f"/home/{USER}/src/site.git", f"/home/{USER}/work")
as_u("git", "-C", f"/home/{USER}/work", "checkout", "-q", "-b", "main")
commit("version one", ["mkdir -p ~/public_html/app", "cp index.html ~/public_html/app/index.html"])

st, r = u.call("POST", f"/accounts/{acct}/git", {"name": "site", "remote": "~/src/site.git", "branch": "main"})
check(st == 201 and r.get("secret") and r["deploy_key"].startswith("ssh-ed25519"), "the customer adds the repository", f"{st} {r}")
secret, rid = r["secret"], r["id"]
u.wait_job(r["job_id"])
x = repo(u, acct, "site")
check(x.get("status") == "ok" and "version one" in x.get("commit", "") and os.path.isdir(f"/home/{USER}/repositories/site/.git"), "it is cloned", str(x))

st, r = u.call("POST", f"/git/{rid}/deploy")
j = u.wait_job(r["job_id"])
out = (j.get("result") or {}).get("output", "")
check(j["status"] == "succeeded" and "$ cp index.html" in out, "a deploy runs .xcp.yml", out[-400:])
st, body = site(f"{USER}.xcp.test", "/app/index.html")
check(st == 200 and body.strip() == "version one", "the page is deployed", f"{st} {body[:80]}")
owner = subprocess.run(["stat", "-c", "%U", f"/home/{USER}/public_html/app/index.html"], capture_output=True, text=True).stdout.strip()
check(owner == USER, "as the account's user", owner)

# A push, then GitHub's webhook.
commit("version two", ["cp index.html ~/public_html/app/index.html"])
st, r = hook(rid, secret, {"ref": "refs/heads/main"}, sig="sha256=" + "0" * 64)
check(st == 403, "a bad signature is refused", f"{st} {r}")
st, r = hook(rid, secret, {"ref": "refs/heads/other"})
check(st == 202 and r["result"].startswith("skipped"), "a push to another branch is skipped", f"{st} {r}")
st, r = hook(rid, secret, {"ref": "refs/heads/main"})
check(st == 202 and r["result"] == "deploy queued", "a signed push queues a deploy", f"{st} {r}")
check(until(lambda: site(f"{USER}.xcp.test", "/app/index.html")[1].strip() == "version two"), "the new version is deployed",
      site(f"{USER}.xcp.test", "/app/index.html")[1][:80])
check(until(lambda: "version two" in repo(u, acct, "site").get("commit", "")), "and the commit is shown", str(repo(u, acct, "site")))

# A failing command.
commit("version three", ["false"])
st, r = u.call("POST", f"/git/{rid}/deploy")
u.wait_job(r["job_id"])
x = repo(u, acct, "site")
check(x.get("status") == "failed", "a failing command fails the deploy", str(x))

# An empty repository, for pushes over SSH.
st, r = u.call("POST", f"/accounts/{acct}/git", {"name": "empty", "remote": "", "branch": "main"})
u.wait_job(r["job_id"])
cfg = as_u("git", "-C", f"/home/{USER}/repositories/empty", "config", "receive.denyCurrentBranch").stdout.strip()
check(repo(u, acct, "empty").get("status") == "ok" and cfg == "updateInstead", "an empty repository takes pushes into its tree", cfg)
st, r = u.call("POST", f"/accounts/{acct}/git", {"name": "x", "remote": "file:///etc/passwd", "branch": "main"})
check(st == 400, "a file:// remote is refused", f"{st}")

for user, aid in ((USER, acct), ("gitd2", a2["id"])):
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
for pid in (p["id"], p2["id"]):
    api("DELETE", f"/packages/{pid}")
for fid in (fl["id"], fl2["id"]):
    api("DELETE", f"/feature-lists/{fid}")
finish()
