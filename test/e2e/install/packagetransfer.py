#!/usr/bin/env python3
"""End-to-end test of the import and export of packages as JSON (ADM-PKG-04,
ADR-0074), run as root on a server where XCP is installed: the export is a
document of names; importing it again changes nothing; a document with a new
feature list and packages is checked, then made; a mistake makes nothing and
is named; other settings under an existing name need overwrite; an account
made on an imported package gets its limits; customers are refused."""
from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "package transfer test password 1234"
LIST, SMALL, BIG = "Transfer test list", "Transfer small", "Transfer big"


def clean():
    st, ex = api("GET", "/accounts")
    for a in ex["items"]:
        if a["username"] == "pt1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "pt1"})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in (SMALL, BIG):
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == LIST:
            api("DELETE", f"/feature-lists/{f['id']}")


clean()
st, doc = api("GET", "/packages/export")
check(st == 200 and doc["format"] == "xcp-packages" and doc["version"] == 1 and doc["packages"] and doc["feature_lists"], "the export is a document of packages and lists", f"{st} {str(doc)[:200]}")
check("id" not in doc["packages"][0] and "id" not in doc["feature_lists"][0] and doc["packages"][0]["feature_list"], "it has names, not ids", str(doc["packages"][0])[:200])

st, r = api("POST", "/packages/import", doc)
check(st == 200 and r["applied"] and r["errors"] == 0 and all(x["action"] == "unchanged" for x in r["rows"]), "importing it again changes nothing", f"{st} {str(r)[:300]}")

new = {"format": "xcp-packages", "version": 1,
       "feature_lists": [{"name": LIST, "features": ["domains", "email", "mysql"]}],
       "packages": [{"name": SMALL, "feature_list": LIST, "limits": {"disk_mb": 1234, "mailboxes": 3, "shell": "none"}},
                    {"name": BIG, "feature_list": LIST, "limits": {"disk_mb": 20000, "shell": "none"}}]}
st, r = api("POST", "/packages/import?dry_run=true", new)
check(st == 200 and r["dry_run"] and not r["applied"] and r["errors"] == 0 and sum(x["action"] == "create" for x in r["rows"]) == 3, "a dry run says what it would make", f"{st} {str(r)[:300]}")
st, pk = api("GET", "/packages")
check(not any(p["name"] == SMALL for p in pk["items"]), "and makes nothing")

bad = {**new, "packages": new["packages"] + [{"name": "Broken", "feature_list": "Nowhere", "limits": {}}, {"name": "Neg", "feature_list": LIST, "limits": {"disk_mb": -1}}]}
st, r = api("POST", "/packages/import", bad)
errs = {x["name"]: x["error"] for x in r["rows"] if x["action"] == "error"}
check(st == 200 and not r["applied"] and set(errs) == {"Broken", "Neg"}, "mistakes make nothing and are named", f"{st} {errs}")
st, pk = api("GET", "/packages")
check(not any(p["name"] == SMALL for p in pk["items"]), "no package was made")

st, r = api("POST", "/packages/import", new)
check(st == 200 and r["applied"] and r["errors"] == 0, "the good document is made", f"{st} {str(r)[:300]}")
st, pk = api("GET", "/packages")
small = next((p for p in pk["items"] if p["name"] == SMALL), None)
check(small and small["limits"]["disk_mb"] == 1234 and small["limits"]["mailboxes"] == 3, "with its limits", str(small)[:200])

new["packages"][0]["limits"]["disk_mb"] = 4321
st, r = api("POST", "/packages/import", new)
check(st == 200 and not r["applied"] and r["errors"] == 1, "other settings under an existing name are refused", f"{st} {str(r)[:300]}")
st, r = api("POST", "/packages/import?overwrite=true", new)
st2, pk = api("GET", "/packages")
small = next(p for p in pk["items"] if p["name"] == SMALL)
check(st == 200 and r["applied"] and small["limits"]["disk_mb"] == 4321, "with overwrite they are replaced", f"{st} {small['limits']}")

st, a = api("POST", "/accounts", {"username": "pt1", "domain": "pt1.xcp.test", "package_id": small["id"], "password": PW})
wait_job(a["job_id"])
owner = Session()
owner.login("pt1", PW)
st, ex = api("GET", f"/accounts/{a['id']}")
check(st == 200 and ex.get("package_id") == small["id"], "an account can use an imported package", f"{st}")
st, r = owner.call("GET", "/packages/export")
check(st == 403, "a customer cannot export", f"{st}")
st, r = owner.call("POST", "/packages/import", new)
check(st == 403, "or import", f"{st}")
st, r = api("POST", "/packages/import", {"format": "other", "version": 1, "feature_lists": [], "packages": []})
check(st == 400, "a document of another format is refused", f"{st}")
st, ev = api("GET", "/audit?action=package.import&limit=10")
check(st == 200 and len(ev["items"]) >= 2, "imports are in the audit log", f"{st}")

clean()
finish()
