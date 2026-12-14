#!/usr/bin/env python3
"""End-to-end test of the plugin manager (ADM-DEV-03, ADR-0115), run as root on a server where XCP is installed. A bundle is
installed (switched off), switched on, opened through a token address that works without any cookie and is sent with a CSP
that sandboxes it, updated (only to a newer version), refused when it holds a link, server-side code or a name that climbs,
switched off and uninstalled; its files go with it and every step is in the audit log."""
import io, json, os, re, sqlite3, ssl, tarfile, urllib.request, urllib.error

from xcpe2e import Session, admin, check, finish

s = admin()
api = s.call
ctx = ssl.create_default_context(cafile="/etc/xcp/ssl/panel.crt")
BASE = "https://127.0.0.1:2443"
DIR = "/var/lib/xcp/plugins"


def tgz(files, links=()):
    b = io.BytesIO()
    with tarfile.open(fileobj=b, mode="w:gz") as t:
        for name, body in files.items():
            i = tarfile.TarInfo(name)
            i.size = len(body)
            t.addfile(i, io.BytesIO(body.encode()))
        for name, target in links:
            i = tarfile.TarInfo(name)
            i.type, i.linkname = tarfile.SYMTYPE, target
            t.addfile(i)
    return b.getvalue()


def manifest(version, roles=("admin", "user")):
    return json.dumps({"id": "e2eplug", "name": "E2E plugin", "version": version, "description": "test", "author": "xcp",
                       "entries": [{"label": "Hello", "path": "index.html", "roles": list(roles)}]})


def bundle(version, **kw):
    return tgz({"plugin.json": manifest(version, **kw), "index.html": f'<script src="xcp-sdk.js"></script><h1>version {version}</h1>', "app.css": "h1{color:red}"})


def post(data, session=s):
    req = urllib.request.Request(BASE + "/api/v1/server/plugins", data=data, method="POST", headers={"Content-Type": "application/gzip", "X-CSRF-Token": session.csrf})
    try:
        with session.opener.open(req) as r:
            return r.status, json.loads(r.read())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"null")


def fetch(path):
    """Without a cookie, as the sandboxed frame does."""
    try:
        with urllib.request.urlopen(urllib.request.Request(BASE + path), context=ctx) as r:
            return r.status, dict(r.headers), r.read().decode()
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read().decode(errors="replace")


def clean():
    api("DELETE", "/server/plugins/e2eplug")


clean()
try:
    st, r = post(bundle("1.0.0"))
    check(st == 201 and r["action"] == "installed" and r["plugin"]["enabled"] is False, "a bundle is installed, switched off", f"{st} {r}")
    st, me = api("GET", "/me/plugins")
    check(st == 200 and not [m for m in me["items"] if m["plugin_id"] == "e2eplug"], "it is not in the menu while off", f"{me}")
    st, r = api("POST", "/me/plugins/e2eplug/open", {"index": 0})
    check(st == 404, "and cannot be opened", f"{st}")
    st, r = api("PUT", "/server/plugins/e2eplug", {"enabled": True})
    check(st == 200 and r["enabled"], "it is switched on", f"{st}")
    st, me = api("GET", "/me/plugins")
    check([m["label"] for m in me["items"] if m["plugin_id"] == "e2eplug"] == ["Hello"], "its page is in the menu", f"{me}")
    st, o = api("POST", "/me/plugins/e2eplug/open", {"index": 0})
    check(st == 200 and re.match(r"^/plugin-ui/e2eplug\.[0-9a-z]+\.[0-9a-f]{64}/index\.html$", o["url"]), "the page has a token address", f"{st} {o}")
    st, h, body = fetch(o["url"])
    csp = h.get("Content-Security-Policy", "")
    check(st == 200 and "version 1.0.0" in body and "sandbox allow-scripts" in csp and "allow-same-origin" not in csp and "connect-src 'none'" in csp and h.get("X-Content-Type-Options") == "nosniff" and h.get("X-Frame-Options") == "SAMEORIGIN", "it is served with no cookie and sandboxed", f"{st} {csp}")
    base = o["url"].rsplit("/", 1)[0]
    st, h, body = fetch(base + "/app.css")
    check(st == 200 and h.get("Content-Type", "").startswith("text/css"), "its other files are served by type", f"{st}")
    st, h, body = fetch(base + "/xcp-sdk.js")
    check(st == 200 and "xcp:toast" in body, "the panel's script for plugins is served", f"{st}")
    for bad in ("/../plugin.json", "/%2e%2e/plugin.json", "/nope.html"):
        st, h, body = fetch(base + bad)
        check(st in (400, 403, 404) or '"id"' not in body, f"{bad} serves nothing outside", f"{st}")
    st, h, body = fetch(o["url"].replace("/index.html", "x/index.html")[:-5] + "html")
    check(st == 403, "a changed token is refused", f"{st}")

    st, r = post(bundle("1.0.0"))
    check(st == 409, "the same version is refused", f"{st} {r}")
    st, r = post(bundle("0.9.0"))
    check(st == 409, "an older one too", f"{st}")
    st, r = post(bundle("1.1.0"))
    check(st == 200 and r["action"] == "updated" and r["previous"] == "1.0.0" and r["plugin"]["enabled"], "a newer one updates it and keeps it on", f"{st} {r}")
    st, o = api("POST", "/me/plugins/e2eplug/open", {"index": 0})
    st, h, body = fetch(o["url"])
    check("version 1.1.0" in body, "and the new files are served", body[:80])

    bad = {
        "a symlink": tgz({"plugin.json": manifest("2.0.0"), "index.html": "x"}, links=[("evil.html", "/etc/passwd")]),
        "server-side code": tgz({"plugin.json": manifest("2.0.0"), "index.html": "x", "shell.php": "<?php"}),
        "a name that climbs": tgz({"plugin.json": manifest("2.0.0"), "index.html": "x", "../../etc/evil.html": "x"}),
        "no manifest": tgz({"index.html": "x"}),
        "a role that does not exist": tgz({"plugin.json": manifest("2.0.0", roles=("root",)), "index.html": "x"}),
        "not a bundle": b"hello",
    }
    for what, data in bad.items():
        st, r = post(data)
        check(st == 400, f"{what} is refused", f"{st} {r}")
    st, lst = api("GET", "/server/plugins")
    check(len(lst["items"]) >= 1 and [p["version"] for p in lst["items"] if p["id"] == "e2eplug"] == ["1.1.0"], "refused bundles change nothing", f"{lst}")
    check(not os.path.exists(os.path.join(DIR, "evil.html")) and not os.path.exists("/etc/evil.html"), "and write nothing", "")
    check(not [f for f in os.listdir(DIR) if f.startswith(".unpack-") or f.endswith(".old")], "leave no unpacking folders", str(os.listdir(DIR)))
    st, r = Session().call("GET", "/server/plugins")
    check(st in (401, 403), "it needs a sign-in", f"{st}")

    st, r = api("PUT", "/server/plugins/e2eplug", {"enabled": False})
    st, h, body = fetch(o["url"])
    check(st == 404, "a plugin that is switched off is not served", f"{st}")
    st, r = api("DELETE", "/server/plugins/e2eplug")
    check(st == 204 and not os.path.exists(os.path.join(DIR, "e2eplug")), "uninstalling removes its files", f"{st}")
    st, lst = api("GET", "/server/plugins")
    check(not [p for p in lst["items"] if p["id"] == "e2eplug"], "and the plugin", "")

    db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
    acts = {a for (a,) in db.execute("SELECT action FROM audit_events WHERE action LIKE 'plugin.%'")}
    db.close()
    check({"plugin.installed", "plugin.updated", "plugin.enable", "plugin.disable", "plugin.uninstall"} <= acts, "every step is in the audit log", f"{acts}")
finally:
    clean()
finish()
