#!/usr/bin/env python3
"""End-to-end test of the temporary preview name (USR-DOM-08, ADR-0088), run as
root on a server where XCP is installed: without a preview domain the customer
cannot turn it on; with one, the site answers on its preview name over HTTP
with the page the customer put there and a noindex header, and not on a name
made up; other web settings keep it; an alias and another account's domain are
refused; turning it off (or taking the preview domain away) stops it."""
import http.client, time

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "preview test password 1234"
HOST = "pv1.xcp.test"
PD = "preview.xcp.test"


def get(host, path="/"):
    c = http.client.HTTPConnection("127.0.0.1", 80, timeout=10)
    c.request("GET", path, headers={"Host": host})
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


def set_pd(value):
    st, r = api("PUT", "/server/settings", {"values": {"web.preview_domain": value}})
    return st, r


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("pv1", "pv2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            if "job_id" in t:
                wait_job(t["job_id"])


clean()
set_pd("")
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "pv1", "domain": HOST, "package_id": pkg, "password": PW})
wait_job(a["job_id"])
A1 = a["id"]
owner = Session()
owner.login("pv1", PW)
st, doms = owner.call("GET", f"/accounts/{A1}/domains")
D = doms["items"][0]["id"]
as_user("pv1", "/home/pv1/public_html/index.html", "preview-page-pv1\n")
check(until(lambda: "preview-page-pv1" in get(HOST)[2])[0], "the site answers on its own name")

st, w = owner.call("GET", f"/domains/{D}/web")
check(st == 200 and not w["preview_available"], "without a preview domain none is available", str(w)[:150])
st, r = owner.call("PUT", f"/domains/{D}/preview", {"enabled": True})
check(st == 409, "and turning it on is refused", f"{st}")

st, r = owner.call("PUT", "/server/settings", {"values": {"web.preview_domain": PD}})
check(st == 403, "a customer cannot set the preview domain", f"{st}")
for bad in ("*.preview.xcp.test", "not a domain", "x"):
    st, r = set_pd(bad)
    check(st == 400, f"{bad!r} is refused as a preview domain", f"{st}")
st, r = set_pd(PD)
check(st == 200, "the admin sets the preview domain", f"{st} {str(r)[:100]}")
st, w = owner.call("GET", f"/domains/{D}/web")
check(w["preview_available"] and not w["preview"] and not w.get("preview_host"), "now it is available and off", str(w)[:200])

st, r = owner.call("PUT", f"/domains/{D}/preview", {"enabled": True})
check(st == 202 and r["preview"] and r["preview_host"].endswith("." + PD) and r["preview_host"].startswith("pv1-xcp-test-"), "the customer turns it on and gets a name", f"{st} {str(r)[:200]}")
host = r["preview_host"]
wait_job(r["job_id"])
ok, got = until(lambda: "preview-page-pv1" in get(host)[2] and get(host))
check(ok, "the site answers on the preview name", str(got)[:200])
check(get(host)[1].get("x-robots-tag") == "noindex, nofollow", "with a noindex header", str(get(host)[1].get("x-robots-tag")))
check("preview-page-pv1" not in get("other-name-" + host.split("-", 1)[0] + "." + PD)[2], "a name made up under the preview domain does not show it")
check("preview-page-pv1" in get(HOST)[2] and "x-robots-tag" not in get(HOST)[1], "the real name is as before, without the header")

# Other web settings keep it.
st, w = owner.call("GET", f"/domains/{D}/web")
keep = {k: w[k] for k in ("error_pages", "hotlink", "blocked", "compress", "cache_rules", "protected_dirs", "indexes", "hsts")}
keep["compress"] = True
st, r = owner.call("PUT", f"/domains/{D}/web", keep)
wait_job(r["job_id"])
st, w = owner.call("GET", f"/domains/{D}/web")
check(w["preview"] and w["preview_host"] == host and "preview-page-pv1" in get(host)[2], "saving other web settings keeps it", str(w.get("preview_host")))

# Refused: an alias, another account's domain.
st, al = api("POST", f"/accounts/{A1}/domains", {"kind": "alias", "name": "pv1alias.xcp.test", "parent_id": D})
wait_job(al["job_id"])
st, r = owner.call("PUT", f"/domains/{al['id']}/preview", {"enabled": True})
check(st == 400, "an alias has no preview of its own", f"{st}")
st, o2 = api("POST", "/accounts", {"username": "pv2", "domain": "pv2.xcp.test", "package_id": pkg, "password": PW})
wait_job(o2["job_id"])
other = Session()
other.login("pv2", PW)
st, r = other.call("PUT", f"/domains/{D}/preview", {"enabled": True})
check(st in (403, 404), "another account's customer cannot", f"{st}")

# Off, and the preview domain taken away.
st, r = owner.call("PUT", f"/domains/{D}/preview", {"enabled": False})
check(st == 202 and not r["preview"], "the customer turns it off", f"{st}")
wait_job(r["job_id"])
ok, got = until(lambda: "preview-page-pv1" not in get(host)[2])
check(ok, "and the preview name stops showing the site", str(got))
st, r = owner.call("PUT", f"/domains/{D}/preview", {"enabled": True})
wait_job(r["job_id"])
check(until(lambda: "preview-page-pv1" in get(host)[2])[0], "on again")
st, r = set_pd("")
check(st == 200, "the admin takes the preview domain away")
ok, got = until(lambda: "preview-page-pv1" not in get(host)[2])
check(ok, "and every preview stops", str(got))
st, w = owner.call("GET", f"/domains/{D}/web")
check(not w["preview_available"] and not w.get("preview_host"), "the customer sees it unavailable", str(w)[:150])

clean()
finish()
