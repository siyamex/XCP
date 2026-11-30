#!/usr/bin/env python3
"""End-to-end test of the MariaDB server settings (ADM-DB-01), run as root
on a server where XCP is installed: a preset and the admin's values reach
MariaDB after its restart, unknown settings, out-of-range values and a
buffer pool too big for the memory are refused, customers cannot see them,
and the defaults come back at the end."""
import os, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mariadb settings test password 1234"
CONF = "/etc/mysql/mariadb.conf.d/92-xcp-tuning.cnf"


def var(name):
    for _ in range(30):
        r = subprocess.run(["mariadb", "-N", "-B", "-e", f"SELECT @@{name}"], capture_output=True, text=True)
        if r.returncode == 0:
            return r.stdout.strip()
        time.sleep(1)
    return ""


st, v = api("GET", "/server/mysql/settings")
check(st == 200 and v["preset"] == "" and v["memory_mb"] > 0 and v["recommended"] in ("small", "medium", "large") and "max_connections" in v["keys"],
      "the settings and the server's memory", str(v)[:300])
default_conns = v["running"].get("max_connections")
check(default_conns == int(var("max_connections")), "in use is what MariaDB says", f"{default_conns}")

for bad, what in (({"preset": "", "custom": {"skip_grant_tables": 1}}, "an unknown setting"),
                  ({"preset": "", "custom": {"max_connections": 1}}, "too few connections"),
                  ({"preset": "huge", "custom": {}}, "an unknown preset"),
                  ({"preset": "", "custom": {"innodb_buffer_pool_size": v["memory_mb"]}}, "a buffer pool of all the memory")):
    st, r = api("PUT", "/server/mysql/settings", bad)
    check(st == 400, f"{what} is refused", f"{st} {r}")
check(not os.path.exists(CONF), "nothing was written")

st, r = api("PUT", "/server/mysql/settings", {"preset": "small", "custom": {"max_connections": 250, "slow_query_log": 1, "long_query_time": 3}})
check(st == 200 and r["effective"]["innodb_buffer_pool_size"] == 256 and r["effective"]["max_connections"] == 250, "the admin applies a preset and values", f"{st} {r}")
conf = open(CONF).read() if os.path.exists(CONF) else ""
check("innodb_buffer_pool_size = 256M" in conf and "max_connections = 250" in conf, "the file has them", conf)
check(var("max_connections") == "250" and var("innodb_buffer_pool_size") == str(256 << 20) and var("slow_query_log") == "1",
      "MariaDB uses them", f"{var('max_connections')} {var('innodb_buffer_pool_size')}")
check(r["running"].get("max_connections") == 250, "and the panel shows them in use", str(r["running"]))
check(subprocess.run(["systemctl", "is-active", "mariadb"], capture_output=True, text=True).stdout.strip() == "active", "MariaDB is running")

st, pk = api("GET", "/packages")
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "mdb1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mdb1"})
        wait_job(t["job_id"])
st, a = api("POST", "/accounts", {"username": "mdb1", "domain": "mdb1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(a["job_id"])
user = Session()
user.login("mdb1", PW)
st, _ = user.call("GET", "/server/mysql/settings")
check(st == 403, "customers cannot see them", f"{st}")
st, d = user.call("POST", f"/accounts/{a['id']}/database-wizard", {"database": "app", "user": "app", "password": PW})
job = wait_job(d["job_id"]) if st == 202 else {}
check(st == 202 and job.get("status") == "succeeded" and var("max_connections") == "250", "databases still work", f"{st} {job}")

st, r = api("PUT", "/server/mysql/settings", {"preset": "", "custom": {}})
check(st == 200 and not os.path.exists(CONF), "back to MariaDB's defaults", f"{st}")
check(var("max_connections") == str(default_conns), "MariaDB uses its defaults again", var("max_connections"))
st, r = api("GET", "/audit?action=server.mysql&limit=5")
check(len(r["items"]) >= 2, "the changes are audited", str(r)[:200])

st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mdb1"})
wait_job(t["job_id"])
finish()
