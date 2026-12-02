#!/usr/bin/env python3
"""End-to-end test of a Redis per account (USR-DB-09, ADR-0065), run as root
on a server where XCP is installed: the shared Redis is off; an account's
Redis runs as the account on a socket in a 0700 folder; the account (and
its PHP) uses it, another account cannot; CONFIG is gone and the memory is
the one chosen; flush, suspension, off and termination work."""
import os, pwd, subprocess, time

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "redis test password 1234"
SOCK = "/home/rds1/.redis/redis.sock"


def as_user(user, *args):
    r = subprocess.run(["runuser", "-u", user, "--", *args], capture_output=True, text=True, cwd="/")
    return (r.stdout + r.stderr).strip()


def unit():
    return subprocess.run(["systemctl", "is-active", "xcp-redis-rds1.service"], capture_output=True, text=True).stdout.strip()


st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("rds1", "rds2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
default = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user in ("rds1", "rds2"):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": default, "password": PW})
    wait_job(a["job_id"])
    accts[user] = a["id"]
A1 = accts["rds1"]

listening = subprocess.run(["ss", "-ltn"], capture_output=True, text=True).stdout
if ":6379 " in listening:
    # xcp-install turns off the shared Redis only when it installs redis-server itself.
    print("NOTE a shared Redis listens on 6379: it was installed before XCP")
st, r = api("GET", f"/accounts/{A1}/redis")
check(st == 200 and not r["enabled"] and r["socket"] == SOCK, "Redis is off for a new account", str(r))
st, r = api("PUT", f"/accounts/{A1}/redis", {"enabled": True, "memory_mb": 4})
check(st == 400, "too little memory is refused", str(st))
st, r = api("PUT", f"/accounts/{A1}/redis", {"enabled": True, "memory_mb": 32})
check(st == 202, "the admin turns it on", f"{st} {r}")
wait_job(r["job_id"])
for _ in range(30):
    if os.path.exists(SOCK):
        break
    time.sleep(0.5)
uid = pwd.getpwnam("rds1").pw_uid
d = os.stat("/home/rds1/.redis")
check(unit() == "active" and os.path.exists(SOCK) and d.st_uid == uid and oct(d.st_mode & 0o777) == "0o700", "it runs as the account with its socket in a 0700 folder", f"{unit()} {oct(d.st_mode)}")
check(as_user("rds1", "redis-cli", "-s", SOCK, "set", "k", "v") == "OK" and as_user("rds1", "redis-cli", "-s", SOCK, "get", "k") == "v", "the account uses it")
other = as_user("rds2", "redis-cli", "-s", SOCK, "ping")
check("PONG" not in other and ("ermission denied" in other or "No such file" in other or "Could not connect" in other), "another account cannot reach it", other)
check("ERR" in as_user("rds1", "redis-cli", "-s", SOCK, "CONFIG", "GET", "maxmemory"), "CONFIG is not there to raise its limits")
info = as_user("rds1", "redis-cli", "-s", SOCK, "INFO", "memory")
check("maxmemory:33554432" in info and "maxmemory_policy:allkeys-lru" in info, "its memory is the one chosen, evicting the oldest", info[-300:])
php = subprocess.run(["php", "-m"], capture_output=True, text=True).stdout
if "redis" in php.split():
    out = as_user("rds1", "php", "-r", f'$r = new Redis(); $r->connect("{SOCK}"); echo $r->get("k");')
    check(out == "v", "PHP's Redis extension reaches it", out)
st, r = api("GET", f"/accounts/{A1}/redis")
check(r["active"] == "active" and r["keys"] >= 1 and r["used_bytes"] > 0, "the panel shows it running with its keys", str(r))
st, _ = api("POST", f"/accounts/{A1}/redis/flush")
check(st == 204 and as_user("rds1", "redis-cli", "-s", SOCK, "dbsize") == "0", "flush empties it")

st, t = api("POST", f"/accounts/{A1}/suspend", {"reason": "e2e"})
wait_job(t["job_id"])
check(unit() != "active", "a suspended account's Redis stops", unit())
st, t = api("POST", f"/accounts/{A1}/unsuspend")
wait_job(t["job_id"])
for _ in range(20):
    if unit() == "active":
        break
    time.sleep(0.5)
check(unit() == "active", "unsuspended, it runs again", unit())
st, r = api("PUT", f"/accounts/{A1}/redis", {"enabled": False})
wait_job(r["job_id"])
check(unit() != "active", "turned off, it stops", unit())

for user, aid in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user})
    wait_job(t["job_id"])
check(not os.path.exists("/etc/systemd/system/xcp-redis-rds1.service") and not os.path.exists("/etc/xcp/redis/rds1.conf"), "terminating removes it")
finish()
