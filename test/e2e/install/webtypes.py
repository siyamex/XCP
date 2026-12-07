#!/usr/bin/env python3
"""End-to-end test of content types and handlers per domain (USR-WEB-07,
ADR-0075), run as root on a server where XCP is installed: a file type given
a content type is sent with it; html run as PHP is run by the account's PHP-FPM
pool (which accepts the type); a type set to download is sent as an
attachment; php cannot be sent as text; a type in two rules, an unknown
handler and a bad content type are refused; a sub-user needs the websites area."""
import http.client

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "mime types test password 1234"
HOST = "mm1.xcp.test"


def get(path):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": HOST})
    r = c.getresponse()
    body = r.read().decode(errors="replace")
    headers = {k.lower(): v for k, v in r.getheaders()}
    c.close()
    return r.status, headers, body


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] == "mm1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "mm1"})
            wait_job(t["job_id"])


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "mm1", "domain": HOST, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("mm1", PW)
st, doms = owner.call("GET", f"/accounts/{A1}/domains")
D = doms["items"][0]["id"]
as_user("mm1", "/home/mm1/public_html/page.html", "<p>six times seven is <?php echo 6 * 7; ?></p>\n")
as_user("mm1", "/home/mm1/public_html/doc.pdf", "not really a pdf\n")
as_user("mm1", "/home/mm1/public_html/mod.wasm", "\x00asm")

st, w = owner.call("GET", f"/domains/{D}/web")
check(st == 200 and w.get("mime_types") == [] and w.get("handlers") == [], "a new domain has no rules", f"{st} {str(w)[:200]}")
st, _, body = get("/page.html")
check("<?php" in body, "html is sent as it is before any rule (the code shows)", body[:80])

settings = {k: w[k] for k in ("error_pages", "hotlink", "blocked", "compress", "cache_rules", "protected_dirs", "indexes", "hsts")}
settings["mime_types"] = [{"extensions": ["wasm"], "type": "application/wasm"}]
settings["handlers"] = [{"extensions": ["html"], "handler": "php"}, {"extensions": ["pdf"], "handler": "download"}]
st, r = owner.call("PUT", f"/domains/{D}/web", settings)
check(st == 202 and r.get("job_id"), "the rules are saved", f"{st} {str(r)[:200]}")
wait_job(r["job_id"])

st, h, body = get("/page.html")
check(st == 200 and "42" in body and "<?php" not in body, "html runs as PHP", f"{st} {body[:120]}")
st, h, body = get("/mod.wasm")
check(st == 200 and h.get("content-type", "").startswith("application/wasm"), "wasm has its content type", str(h.get("content-type")))
st, h, body = get("/doc.pdf")
check(st == 200 and "attachment" in h.get("content-disposition", "") and h.get("content-type", "").startswith("application/octet-stream"), "a pdf is sent as a download", str(h))

st, r2 = owner.call("GET", f"/domains/{D}/web")
check(st == 200 and r2["handlers"][0]["extensions"] == ["html"] and r2["mime_types"][0]["type"] == "application/wasm", "they are read back", str(r2)[:300])

# Refused.
for what, change in {
    "php as text": {"handlers": [{"extensions": ["php"], "handler": "static"}]},
    "a type in two rules": {"handlers": [{"extensions": ["html"], "handler": "php"}, {"extensions": ["html"], "handler": "download"}]},
    "an unknown handler": {"handlers": [{"extensions": ["cgi"], "handler": "cgi-script"}]},
    "a content type with a newline": {"mime_types": [{"extensions": ["x"], "type": "text/plain\nRequire all granted"}]},
    "a content type without a slash": {"mime_types": [{"extensions": ["x"], "type": "plain"}]},
}.items():
    st, r = owner.call("PUT", f"/domains/{D}/web", {**settings, **change})
    check(st == 400, f"{what} is refused", f"{st} {str(r)[:120]}")

# Taking the rules away puts everything back, including the pool's accepted types.
settings["mime_types"], settings["handlers"] = [], []
st, r = owner.call("PUT", f"/domains/{D}/web", settings)
wait_job(r["job_id"])
st, h, body = get("/page.html")
check("<?php" in body, "without the rule html is sent as it is again", body[:80])

# A sub-user needs the websites area.
for name, perm, want in (("web", "websites", 202), ("mailer", "email", 403)):
    owner.call("POST", f"/accounts/{A1}/team", {"name": name, "password": PW, "permissions": [perm]})
    s = Session()
    s.login(f"mm1.{name}", PW)
    s.call("POST", "/me/password", {"current_password": PW, "new_password": PW + "x"})
    st, r = s.call("PUT", f"/domains/{D}/web", settings)
    check(st == want, f"{name} ({perm}) saves web settings: {want}", f"{st}")

clean()
finish()
