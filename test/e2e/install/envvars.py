#!/usr/bin/env python3
"""End-to-end test of environment variables per domain (USR-ADV-05,
ADR-0076), run as root on a server where XCP is installed: a PHP script reads
the variables from $_SERVER and getenv(), values with quotes, backslashes and
spaces arrive as they were given, saving the other web settings keeps them,
reserved names, new lines and ${...} are refused, taking them away removes
them, the values are not in the audit log, and a sub-user needs the websites
area."""
import http.client, json

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "env vars test password 1234"
HOST = "ev1.xcp.test"
SECRET = r'pa"ss \ word with spaces #1'


def get(path):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": HOST})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    c.close()
    return r.status, body


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "ev1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "ev1"})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ev1", "domain": HOST, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("ev1", PW)
st, doms = owner.call("GET", f"/accounts/{A1}/domains")
D = doms["items"][0]["id"]
as_user("ev1", "/home/ev1/public_html/env.php",
        "<?php echo json_encode(['server' => $_SERVER['EV_SECRET'] ?? null, 'getenv' => getenv('EV_SECRET') ?: null, 'mode' => $_SERVER['ev_mode'] ?? null]);\n")

st, w = owner.call("GET", f"/domains/{D}/web")
check(st == 200 and w.get("env") == [], "a new domain has none", f"{st} {str(w)[:120]}")
st, body = get("/env.php")
check(st == 200 and json.loads(body) == {"server": None, "getenv": None, "mode": None}, "the script sees nothing", body[:120])

st, r = owner.call("PUT", f"/domains/{D}/env", {"vars": [{"name": "EV_SECRET", "value": SECRET}, {"name": "ev_mode", "value": "production"}]})
check(st == 202 and r.get("job_id"), "they are saved", f"{st} {str(r)[:200]}")
wait_job(r["job_id"])
st, body = get("/env.php")
got = json.loads(body) if st == 200 else {}
check(got.get("server") == SECRET and got.get("mode") == "production", "the script reads them from $_SERVER, exactly as given", body[:200])
check(got.get("getenv") == SECRET, "and from getenv()", body[:200])

# Saving the other web settings does not touch them.
st, w = owner.call("GET", f"/domains/{D}/web")
check(st == 200 and [v["name"] for v in w["env"]] == ["EV_SECRET", "ev_mode"], "they are read back", str(w.get("env")))
keep = {k: w[k] for k in ("error_pages", "hotlink", "blocked", "compress", "cache_rules", "protected_dirs", "indexes", "hsts")}
keep["compress"] = True
st, r = owner.call("PUT", f"/domains/{D}/web", keep)
wait_job(r["job_id"])
st, w = owner.call("GET", f"/domains/{D}/web")
st2, body = get("/env.php")
check(len(w["env"]) == 2 and json.loads(body)["server"] == SECRET, "saving other web settings keeps them", f"{len(w['env'])} {body[:100]}")

# Refused.
for what, v in {
    "a reserved name": [{"name": "PATH", "value": "/tmp"}],
    "LD_PRELOAD": [{"name": "LD_PRELOAD", "value": "/tmp/x.so"}],
    "a server variable": [{"name": "REMOTE_ADDR", "value": "1.2.3.4"}],
    "a bad name": [{"name": "A B", "value": "x"}],
    "a new line": [{"name": "OK", "value": "x\nRequire all granted"}],
    "substitution": [{"name": "OK", "value": "${APACHE_RUN_USER}"}],
    "a name twice": [{"name": "OK", "value": "1"}, {"name": "OK", "value": "2"}],
    "a long value": [{"name": "OK", "value": "x" * 2000}],
}.items():
    st, r = owner.call("PUT", f"/domains/{D}/env", {"vars": v})
    check(st == 400, f"{what} is refused", f"{st} {str(r)[:120]}")
st, body = get("/env.php")
check(json.loads(body)["server"] == SECRET, "and the saved ones are as they were")

# Audit: names yes, values never.
st, ev = api("GET", "/audit?action=domain.env&limit=10")
text = json.dumps(ev)
check(st == 200 and "EV_SECRET" in text and "production" not in text and "word with spaces" not in text, "the audit log has the names and not the values", f"{st}")

# Another account cannot, and a sub-user needs the websites area.
st, o2 = api("POST", "/accounts", {"username": "ev2", "domain": "ev2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("ev2", PW)
st, r = other.call("PUT", f"/domains/{D}/env", {"vars": []})
check(st in (403, 404), "another account's owner cannot", f"{st}")
api("POST", f"/accounts/{o2['id']}/terminate", {"confirm": "ev2"})
for name, perm, want in (("web", "websites", 202), ("mailer", "email", 403)):
    owner.call("POST", f"/accounts/{A1}/team", {"name": name, "password": PW, "permissions": [perm]})
    s = Session()
    s.login(f"ev1.{name}", PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("PUT", f"/domains/{D}/env", {"vars": [{"name": "EV_SECRET", "value": SECRET}, {"name": "ev_mode", "value": "production"}]})
    check(st == want, f"{name} ({perm}) sets them: {want}", f"{st}")

# Away.
st, r = owner.call("PUT", f"/domains/{D}/env", {"vars": []})
wait_job(r["job_id"])
st, body = get("/env.php")
check(json.loads(body) == {"server": None, "getenv": None, "mode": None}, "taking them away removes them", body[:120])

clean()
finish()
