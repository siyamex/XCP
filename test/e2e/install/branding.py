#!/usr/bin/env python3
"""End-to-end test of white-label branding (ADM-UI-01, ADR-0046), run as
root on a server where XCP is installed: the admin's name, colour, logo,
footer and login message reach the login page and every login; a reseller's
override them for itself and its customers; images are checked (no SVG) and
served with a long cache; the colour becomes CSS variables."""
import base64, struct, urllib.request, zlib

from xcpe2e import API, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "branding test password 1234"
BASE = API.rsplit("/api/v1", 1)[0]


def png(w, h):
    raw = b"".join(b"\x00" + b"\x10\x80\xf0" * w for _ in range(h))
    chunk = lambda t, d: struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d) & 0xFFFFFFFF)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")


def fetch(path):
    with urllib.request.urlopen(urllib.request.Request(BASE + path), context=_ctx) as r:
        return r.status, r.headers, r.read()


def settings_of(s):
    st, v = s.call("GET", "/branding/settings")
    return {k: v[k] for k in ("product_name", "color", "footer", "login_message", "custom_css")}


before = settings_of(admin_session)
st, r = api("GET", "/branding/settings")
had_logo = r["has_logo"]

# A reseller and two customers.
st, rs = api("GET", "/resellers")
res = next((r for r in rs["items"] if r["username"] == "brr1"), None)
if not res:
    st, res = api("POST", "/resellers", {"username": "brr1", "password": PW, "email": "brr1@example.test",
                                          "limits": {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}})
reseller = Session()
reseller.login("brr1", PW)
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("brc1", "brc2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, fl = reseller.call("GET", "/feature-lists")
st, pk = reseller.call("GET", "/packages")
rpkg = next((p for p in pk["items"] if p["name"] == "Brand"), None)
if not rpkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, rpkg = reseller.call("POST", "/packages", {"name": "Brand", "feature_list_id": fl["items"][0]["id"], "limits": limits})
st, c = reseller.call("POST", "/accounts", {"username": "brc2", "domain": "brc2.xcp.test", "package_id": rpkg["id"], "password": PW})
wait_job(c["job_id"])
st, pk = api("GET", "/packages")
st, c = api("POST", "/accounts", {"username": "brc1", "domain": "brc1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(c["job_id"])
direct, resold = Session(), Session()
direct.login("brc1", PW)
resold.login("brc2", PW)

# The admin's branding.
st, s = api("PUT", "/branding/settings", {"product_name": "E2E Host", "color": "#E11D48", "footer": "© E2E Host", "login_message": "Maintenance\nat night", "custom_css": ".e2e { color: red }"})
check(st == 200 and s["color"] == "#e11d48", "the admin saves a branding", f"{st} {s}")
logo = png(60, 20)
st, s = api("PUT", "/branding/settings/logo", {"data": base64.b64encode(logo).decode()})
check(st == 200 and s["has_logo"], "the admin uploads a PNG logo", f"{st} {s}")
svg = b'<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>'
st, e = api("PUT", "/branding/settings/favicon", {"data": base64.b64encode(svg).decode()})
check(st == 400, "an SVG is refused", f"{st} {e}")
st, e = api("PUT", "/branding/settings", dict(before, custom_css="@import url(/x.css);"))
check(st == 400, "@import in the CSS is refused", f"{st} {e}")

anon = Session()
st, pub = anon.call("GET", "/branding")
check(st == 200 and pub["product_name"] == "E2E Host" and pub["login_message"] == "Maintenance\nat night" and pub["logo_url"], "the login page gets it without signing in", f"{st} {pub}")
st, h, body = fetch(pub["logo_url"])
check(body == logo and h["Content-Type"] == "image/png" and "immutable" in h["Cache-Control"], "the logo is served as it was uploaded, cached for long", f"{h['Content-Type']} {h['Cache-Control']}")
st, h, css = fetch(pub["css_urls"][0])
css = css.decode()
check("--color-blue-600: oklch(from #e11d48 54.6% calc(c * 1.000) h);" in css and ".e2e { color: red }" in css and h["Content-Type"].startswith("text/css"), "the stylesheet has the colour as variables and the CSS", css[:300])

# Who sees what.
st, v = direct.call("GET", "/me/branding")
check(v["product_name"] == "E2E Host" and v["footer"] == "© E2E Host" and v["login_message"] == "", "the admin's customer sees the admin's branding", str(v))
st, e = reseller.call("PUT", "/branding/settings", {"product_name": "Res Brand", "color": "#16a34a", "footer": "", "login_message": "hi", "custom_css": ""})
check(st == 400, "a reseller has no login message", f"{st} {e}")
st, s = reseller.call("PUT", "/branding/settings", {"product_name": "Res Brand", "color": "#16a34a", "footer": "", "login_message": "", "custom_css": ""})
check(st == 200, "a reseller saves its own", f"{st} {s}")
for who, sess in (("the reseller", reseller), ("its customer", resold)):
    st, v = sess.call("GET", "/me/branding")
    check(v["product_name"] == "Res Brand" and v["color"] == "#16a34a" and v["footer"] == "© E2E Host" and "/assets/admin/logo" in v["logo_url"] and len(v["css_urls"]) == 2,
          f"{who} sees the reseller's over the admin's", str(v))
st, v = direct.call("GET", "/me/branding")
check(v["product_name"] == "E2E Host", "the admin's customer is not affected")
st, e = direct.call("PUT", "/branding/settings", before)
check(st == 403, "a customer cannot brand", f"{st}")

# Back as it was.
api("PUT", "/branding/settings", before)
if not had_logo:
    st, s = api("DELETE", "/branding/settings/logo")
    check(st == 200 and not s["has_logo"], "the logo is removed", f"{st} {s}")
reseller.call("PUT", "/branding/settings", {"product_name": "", "color": "", "footer": "", "login_message": "", "custom_css": ""})
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("brc1", "brc2"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
finish()
