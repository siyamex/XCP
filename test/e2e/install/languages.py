#!/usr/bin/env python3
"""End-to-end test of the language manager (ADM-UI-02, ADR-0091), run as root on
a server where XCP is installed: a language is added (off by default, so not
public), switched on (public, with its strings and no sign-in), exported and
imported back under another code, edited, switched off and removed; bad codes,
keys and texts are refused; a customer cannot manage languages; the audit log
has the actions and not the texts."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "languages test password 1234"
anon = Session()


def clean():
    st, r = api("GET", "/server/languages")
    for l in r.get("items", []):
        api("DELETE", f"/server/languages/{l['code']}")


clean()
st, r = anon.call("GET", "/languages")
check(st == 200 and r["items"] == [], "no language is public at first", f"{st} {r}")

strings = {"topbar.logout": "Abmelden", "common.cancel": "Abbrechen", "ssl.multi": "multi\nline"}
st, r = api("PUT", "/server/languages/de", {"name": "Deutsch", "strings": strings})
check(st == 200 and r["code"] == "de" and r["enabled"] is False, "a language is added, off by default", f"{st} {r}")
st, r = anon.call("GET", "/languages")
check(r["items"] == [], "and an off language is not in the public list", f"{r}")
st, r = anon.call("GET", "/languages/de/strings")
check(st == 404, "nor are its strings public", f"{st}")

st, r = api("PUT", "/server/languages/de", {"name": "Deutsch", "enabled": True, "strings": {"topbar.logout": "Abmelden", "common.cancel": "Abbrechen"}})
check(st == 200 and r["enabled"], "switched on", f"{st} {r}")
st, r = anon.call("GET", "/languages")
check(st == 200 and r["items"] == [{"code": "de", "name": "Deutsch"}], "it is public, with its name, without signing in", f"{st} {r}")
st, r = anon.call("GET", "/languages/de/strings")
check(st == 200 and r["strings"]["topbar.logout"] == "Abmelden", "and so are its strings", f"{st} {r}")
st, r = anon.call("GET", "/languages/xx/strings")
check(st == 404, "an unknown language is a 404", f"{st}")

st, r = api("GET", "/server/languages")
check(st == 200 and r["items"][0]["keys"] == 2 and r["items"][0]["enabled"], "the admin's list counts the strings", f"{st} {r}")

# Export, then import under another code.
st, ex = api("GET", "/server/languages/de")
check(st == 200 and ex["strings"]["common.cancel"] == "Abbrechen", "export has the strings", f"{st} {ex}")
st, r = api("PUT", "/server/languages/pt-BR", {"name": "Portugues (Brasil)", "enabled": False, "strings": ex["strings"]})
check(st == 200, "an exported file is imported as another language", f"{st} {r}")
st, r = api("GET", "/server/languages/pt-BR")
check(r["strings"] == ex["strings"] and r["name"] == "Portugues (Brasil)", "with the same strings", f"{r}")

# Edit and switch off.
st, r = api("PUT", "/server/languages/de", {"name": "Deutsch", "enabled": False, "strings": {"topbar.logout": "Ausloggen"}})
st, r = api("GET", "/server/languages/de")
check(r["strings"] == {"topbar.logout": "Ausloggen"} and not r["enabled"], "editing replaces the strings and can switch off", f"{r}")
st, r = anon.call("GET", "/languages/de/strings")
check(st == 404, "a language switched off stops being served", f"{st}")

# Refusals.
for name, code, body in (
    ("English", "en", {"name": "English", "strings": {}}),
    ("a bad code", "de_DE", {"name": "x", "strings": {}}),
    ("no name", "fr", {"name": " ", "strings": {}}),
    ("a bad key", "fr", {"name": "x", "strings": {"a b": "v"}}),
    ("a control character", "fr", {"name": "x", "strings": {"k": "a\u0000b"}}),
    ("a text over 4000 bytes", "fr", {"name": "x", "strings": {"k": "x" * 4001}}),
    ("an unknown field", "fr", {"name": "x", "strings": {}, "bogus": 1}),
):
    st, r = api("PUT", f"/server/languages/{code}", body)
    check(st in (400, 422), f"{name} is refused", f"{st} {str(r)[:150]}")
st, r = api("GET", "/server/languages/fr")
check(st == 404, "and nothing was stored", f"{st}")

# A customer cannot manage languages.
cust_pk = next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "lng1", "domain": "lng1.xcp.test", "package_id": cust_pk, "password": PW})
wait_job(a["job_id"])
cust = Session()
cust.login("lng1", PW)
for method, path in (("GET", "/server/languages"), ("GET", "/server/languages/de"), ("PUT", "/server/languages/de"), ("DELETE", "/server/languages/de")):
    st, r = cust.call(method, path, {"name": "x", "strings": {}} if method == "PUT" else None)
    check(st == 403, f"a customer cannot {method} {path}", f"{st}")
api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "lng1"})

# Audit: the actions, not the texts.
st, au = api("GET", "/audit?limit=100")
rows = [e for e in au.get("items", []) if e.get("action", "").startswith("language.")]
check(any(e["action"] == "language.put" for e in rows), "the audit log has the changes", str([e["action"] for e in au.get("items", [])][:8]))
check("Ausloggen" not in str(au) and "Abbrechen" not in str(au), "and none of the texts")

# Removal.
st, _ = api("DELETE", "/server/languages/de")
check(st == 204, "a language is removed", f"{st}")
st, _ = api("DELETE", "/server/languages/de")
check(st == 404, "removing it twice is a 404", f"{st}")
clean()
finish()
