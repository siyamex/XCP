#!/usr/bin/env python3
"""End-to-end test of a customer's own web server directives (USR-DOM-10,
ADR-0087), run as root on a server where XCP is installed: without the feature
the customer is refused; with it a header the customer sets is sent by the real
Apache, the admin's directive stays beside it, directives outside the short list
(handlers, includes, rewrites, expressions) are refused with their line, one
the server's Apache would not take is refused without breaking the site, taking
the feature away stops them applying, and removing them removes the header."""
import http.client, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "user directives test password 1234"
HOST = "ud1.xcp.test"
FEATURE = "web_directives"


def get(path="/"):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": HOST})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    h = {k.lower(): v for k, v in r.getheaders()}
    c.close()
    return r.status, h, body


def until(cond, seconds=40):
    last = None
    for _ in range(seconds * 2):
        last = cond()
        if last:
            return True, last
        time.sleep(0.5)
    return False, last


def feature(on):
    st, fl = api("GET", "/feature-lists")
    lst = next(f for f in fl["items"] if f["name"] == "Default")
    feats = [f for f in lst["features"] if f != FEATURE] + ([FEATURE] if on else [])
    st, r = api("PUT", f"/feature-lists/{lst['id']}", {"name": lst["name"], "features": feats})
    return st


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "ud1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "ud1"})
            wait_job(t["job_id"])


clean()
feature(False)
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ud1", "domain": HOST, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("ud1", PW)
st, doms = owner.call("GET", f"/accounts/{A1}/domains")
D = doms["items"][0]["id"]
as_user("ud1", "/home/ud1/public_html/index.html", "hello-ud1\n")
check(until(lambda: get()[0] == 200)[0], "the site answers")

st, r = owner.call("GET", f"/domains/{D}/custom-directives")
check(st == 403, "without the feature the customer cannot read them", f"{st}")
st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": 'Header set X-User-Test "one"'})
check(st == 403, "nor set them", f"{st}")

check(feature(True) == 200, "the admin adds the feature to the package's list")
st, r = api("PUT", f"/domains/{D}/web-include", {"content": 'Header set X-Admin-Test "admin"'})
check(st == 200, "the admin sets a directive of their own", f"{st} {r}")
wait_job(r["job_id"])
st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": '# my headers\nHeader set X-User-Test "one"\nExpiresActive On\nExpiresByType text/html "access plus 1 hour"'})
check(st == 200 and r.get("job_id"), "the customer sets directives", f"{st} {str(r)[:200]}")
wait_job(r["job_id"])
ok, got = until(lambda: get()[1].get("x-user-test") == "one" and get()[1])
check(ok, "Apache sends the customer's header", str(got))
check(get()[1].get("x-admin-test") == "admin", "and the admin's too", str(get()[1].get("x-admin-test")))
check("max-age=3600" in get()[1].get("cache-control", ""), "ExpiresByType works", str(get()[1].get("cache-control")))
st, r = owner.call("GET", f"/domains/{D}/custom-directives")
check(st == 200 and "X-User-Test" in r["content"], "they are read back", f"{st}")
st, r = owner.call("GET", f"/domains/{D}/web-include")
check(st == 403, "the customer cannot read the admin's", f"{st}")

for what, text in {
    "a handler": "SetHandler server-status",
    "an include": "Include /etc/passwd",
    "a rewrite": "RewriteEngine On\nRewriteRule ^ /etc/passwd",
    "an expression": 'Header set A "expr=%{file:/etc/passwd}"',
    "a directory section": "<Directory /home>\nRequire all granted\n</Directory>",
    "a php setting": "php_admin_value open_basedir /",
}.items():
    st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": text})
    check(st == 400, f"{what} is refused", f"{st} {str(r)[:120]}")
st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": "Header set X-A 1\nSetHandler x"})
check(st == 400 and "line 2" in str(r), "the refusal names the line", str(r)[:200])
# One that the list allows but Apache refuses in this place (Require outside a section).
st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": "Require all denied"})
check(st in (400, 409), "a directive Apache does not accept here is refused", f"{st} {str(r)[:160]}")
check(get()[0] == 200 and get()[1].get("x-user-test") == "one", "and the site is as it was", f"{get()[0]}")

# Another account's customer cannot.
st, o2 = api("POST", "/accounts", {"username": "ud2", "domain": "ud2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("ud2", PW)
st, r = other.call("PUT", f"/domains/{D}/custom-directives", {"content": "Header set X-A 1"})
check(st in (403, 404), "another account's customer cannot", f"{st}")
api("POST", f"/accounts/{o2['id']}/terminate", {"confirm": "ud2"})

# A sub-user needs the websites area.
for name, perm, want in (("web", "websites", 200), ("mailer", "email", 403)):
    owner.call("POST", f"/accounts/{A1}/team", {"name": name, "password": PW, "permissions": [perm]})
    s = Session()
    s.login(f"ud1.{name}", PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("GET", f"/domains/{D}/custom-directives")
    check(st == want, f"{name} ({perm}) reads them: {want}", f"{st}")

# The feature taken away: they stop applying.
feature(False)
st, r = api("PUT", f"/domains/{D}/web-include", {"content": 'Header set X-Admin-Test "admin"'})
wait_job(r["job_id"])
ok, got = until(lambda: "x-user-test" not in get()[1])
check(ok, "without the feature the header is gone", str(got))
feature(True)
st, r = api("PUT", f"/domains/{D}/web-include", {"content": 'Header set X-Admin-Test "admin"'})
wait_job(r["job_id"])
ok, got = until(lambda: get()[1].get("x-user-test") == "one")
check(ok, "and back with it", str(got))

st, r = owner.call("PUT", f"/domains/{D}/custom-directives", {"content": ""})
check(st == 200, "the customer removes them", f"{st}")
wait_job(r["job_id"])
ok, got = until(lambda: "x-user-test" not in get()[1])
check(ok and get()[1].get("x-admin-test") == "admin", "the header goes, the admin's stays", str(got))

feature(False)
api("PUT", f"/domains/{D}/web-include", {"content": ""})
clean()
finish()
