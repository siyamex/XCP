#!/usr/bin/env python3
"""End-to-end test of Node.js and Python apps (USR-APP-03, 04; ADR-0059),
run as root on a server where XCP is installed: a customer's Node.js app
answers on its domain as the customer with its environment, comes back after
a crash, stops and starts; certificate checks still reach the folder; a
Python ASGI app gets its virtualenv and answers on a subdomain; suspension
stops the apps; another customer sees none of it; removing an app gives the
domain its folder back; terminating removes the units."""
import os, pwd, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "apps test password 1234"
USER, DOMAIN = "app1", "app1.xcp.test"
HOME = f"/home/{USER}"


def get(host, path="/"):
    r = subprocess.run(["curl", "-s", "-m", "10", "-o", "-", "-w", "\n%{http_code}", "--resolve", f"{host}:80:127.0.0.1", f"http://{host}{path}"],
                       capture_output=True, text=True)
    body, _, code = r.stdout.rpartition("\n")
    return code, body


def wait_for(host, want, path="/", tries=60):
    code, body = "", ""
    for _ in range(tries):
        code, body = get(host, path)
        if want in body:
            return code, body
        time.sleep(0.5)
    return code, body


def put_file(rel, text):
    path = os.path.join(HOME, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w") as f:
        f.write(text)
    pw = pwd.getpwnam(USER)
    p = os.path.dirname(path)
    while p.startswith(HOME + "/") or p == HOME + "/" + rel.split("/")[0]:
        os.chown(p, pw.pw_uid, pw.pw_gid)
        p = os.path.dirname(p)
    os.chown(path, pw.pw_uid, pw.pw_gid)


def unit_active(app_id):
    return subprocess.run(["systemctl", "is-active", f"xcp-app-{USER}-{app_id.lower()}.service"], capture_output=True, text=True).stdout.strip()


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("app1", "app2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("app1", "app2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
u1, u2 = Session(), Session()
u1.login(USER, PW)
u2.login("app2", PW)
A1 = accts[USER]

st, o = u1.call("GET", f"/accounts/{A1}/apps")
check(st == 200 and o["node"] and o["python"], "the runtimes are installed", str(o))
primary = next(d for d in o["domains"] if d["name"] == DOMAIN)

put_file("apps/web/package.json", '{"name": "web", "version": "1.0.0", "private": true}\n')
put_file("apps/web/server.js", """const http = require("http");
http.createServer((req, res) => {
  res.end(`hello ${process.env.GREETING} uid=${process.getuid()} host=${req.headers.host} proto=${req.headers["x-forwarded-proto"]} pid=${process.pid}`);
}).listen(process.env.PORT, process.env.HOST);
""")
os.makedirs("/var/www/xcp-acme", exist_ok=True)  # where AutoSSL answers the checks for every site
with open("/var/www/xcp-acme/apps-e2e-token", "w") as f:
    f.write("challenge-ok")
os.chmod("/var/www/xcp-acme/apps-e2e-token", 0o644)

st, app = u1.call("POST", f"/accounts/{A1}/apps", {"domain_id": primary["id"], "kind": "node", "root": "apps/web", "entry": "server.js"})
check(st == 202 and app["port"] >= 20000, "the customer makes a Node.js app", f"{st} {app}")
u1.wait_job(app["job_id"])
st, r = u1.call("POST", f"/apps/{app['id']}/install")
job = u1.wait_job(r["job_id"])
check(job["status"] == "succeeded", "npm install runs as the customer", str(job)[:400])
st, r = u1.call("PUT", f"/apps/{app['id']}", {"root": "apps/web", "entry": "server.js", "env": {"GREETING": "world"}})
u1.wait_job(r["job_id"])
uid = pwd.getpwnam(USER).pw_uid
code, body = wait_for(DOMAIN, "hello world")
check(code == "200" and f"uid={uid}" in body and f"host={DOMAIN}" in body and "proto=http" in body,
      "the domain answers from the app, as the customer, with its environment", f"{code} {body}")
code, body = get(DOMAIN, "/.well-known/acme-challenge/apps-e2e-token")
os.remove("/var/www/xcp-acme/apps-e2e-token")
check(body == "challenge-ok", "certificate checks still reach the folder", f"{code} {body}")
check(subprocess.run(["sh", "-c", f"stat -c %a /etc/xcp/apps/{USER}-{app['id'].lower()}.env"], capture_output=True, text=True).stdout.strip() == "600",
      "the environment file is root's only")

# A crash: systemd starts it again.
code, body = get(DOMAIN)
pid = body.split("pid=")[1]
subprocess.run(["kill", "-9", pid])
code, body = wait_for(DOMAIN, "hello world", tries=40)
check("pid=" + pid not in body and "hello world" in body, "after a crash the app comes back", body)

# Stop and start.
st, r = u1.call("POST", f"/apps/{app['id']}/stop")
u1.wait_job(r["job_id"])
code, body = get(DOMAIN)
check(code == "503" and unit_active(app["id"]) != "active", "stopped: the domain answers 503", f"{code} {unit_active(app['id'])}")
st, r = u1.call("POST", f"/apps/{app['id']}/start")
u1.wait_job(r["job_id"])
code, body = wait_for(DOMAIN, "hello world")
check("hello world" in body, "started again", body)
st, logs = u1.call("GET", f"/apps/{app['id']}/logs?lines=50")
check(st == 200 and "Started" in logs["text"], "the log shows the starts", logs["text"][-300:] if logs else "")

# A Python ASGI app on a subdomain, with its virtualenv.
st, sub = u1.call("POST", f"/accounts/{A1}/domains", {"kind": "sub", "name": "api", "parent_id": primary["id"]})
u1.wait_job(sub["job_id"])
put_file("apps/api/main.py", """async def app(scope, receive, send):
    assert scope["type"] == "http"
    await send({"type": "http.response.start", "status": 200, "headers": [(b"content-type", b"text/plain")]})
    await send({"type": "http.response.body", "body": b"asgi says hi"})
""")
put_file("apps/api/requirements.txt", "")
st, py = u1.call("POST", f"/accounts/{A1}/apps", {"domain_id": sub["id"], "kind": "python", "mode": "asgi", "root": "apps/api", "entry": "main:app"})
check(st == 202, "a Python app", f"{st} {py}")
u1.wait_job(py["job_id"])
st, r = u1.call("POST", f"/apps/{py['id']}/install")
job = u1.wait_job(r["job_id"])
check(job["status"] == "succeeded" and os.path.exists(f"{HOME}/apps/api/.venv/bin/uvicorn"), "its virtualenv gets uvicorn", str(job)[-500:])
check(os.stat(f"{HOME}/apps/api/.venv").st_uid == uid, "the virtualenv belongs to the customer")
st, r = u1.call("POST", f"/apps/{py['id']}/restart")
check(st == 204, "restart", f"{st} {r}")
code, body = wait_for("api." + DOMAIN, "asgi says hi")
check(body == "asgi says hi", "the Python app answers on its subdomain", f"{code} {body}")

# Others.
st, r = u2.call("GET", f"/accounts/{A1}/apps")
check(st in (403, 404), "another customer cannot see the apps", str(st))
st, r = u2.call("POST", f"/apps/{app['id']}/stop")
check(st in (403, 404), "nor stop one", str(st))
st, r = u1.call("POST", f"/accounts/{A1}/apps", {"domain_id": primary["id"], "kind": "node", "root": "x", "entry": "x.js"})
check(st == 409, "one app per domain", str(st))
st, r = u1.call("POST", f"/accounts/{A1}/apps", {"domain_id": sub["id"], "kind": "node", "root": "../../etc", "entry": "x.js"})
check(st in (400, 409), "a folder outside the home is refused", str(st))

# Suspension stops them; unsuspending starts them again.
st, r = api("POST", f"/accounts/{A1}/suspend", {"reason": "e2e"})
wait_job(r["job_id"])
check(unit_active(app["id"]) != "active" and unit_active(py["id"]) != "active", "a suspended account's apps stop")
st, r = api("POST", f"/accounts/{A1}/unsuspend")
wait_job(r["job_id"])
code, body = wait_for(DOMAIN, "hello world")
check("hello world" in body, "unsuspended, they run again", body)
u1 = Session()
u1.login(USER, PW)

# Removing an app gives the domain its folder back.
st, r = u1.call("DELETE", f"/apps/{app['id']}")
u1.wait_job(r["job_id"])
code, body = get(DOMAIN)
check("hello world" not in body and not os.path.exists(f"/etc/systemd/system/xcp-app-{USER}-{app['id'].lower()}.service"),
      "a removed app's unit is gone and the domain shows its folder", f"{code} {body[:100]}")

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
left = subprocess.run(["sh", "-c", f"ls /etc/systemd/system/xcp-app-{USER}-* 2>/dev/null | wc -l"], capture_output=True, text=True).stdout.strip()
check(left == "0", "terminating removes the apps", left)
finish()
