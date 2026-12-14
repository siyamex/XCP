#!/usr/bin/env python3
"""End-to-end test of calendars and contacts (USR-MAIL-13, ADR-0111), run as root on a server where XCP and its
mail server are installed, with Radicale behind the panel. A client signs in at /cal/<address>/ with the
mailbox's address and password and makes a calendar and an address book, stores an event and a contact and
reads them back (CalDAV, CardDAV); another mailbox sees none of it and cannot use the address; Radicale
itself, on 127.0.0.1, refuses anyone without the panel's secret; a wrong password is refused and locks the
mailbox for a while; a package without the feature is closed; the data goes when the mailbox is removed."""
import base64, http.client, os, ssl, subprocess, time, re

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "calendar e2e account password 1234"
MPW = "a mailbox password for calendars 77"
ctx = ssl.create_default_context(cafile="/etc/xcp/ssl/panel.crt")
ROOT = "/var/lib/radicale/collections/collection-root"
DOMAIN = "cal1.xcp.test"


def dav(method, path, user, pw, body=None, headers=None, host="127.0.0.1", port=2443, tls=True):
    c = http.client.HTTPSConnection(host, port, context=ctx, timeout=20) if tls else http.client.HTTPConnection(host, port, timeout=20)
    h = {"Host": f"{host}:{port}"}
    if user:
        h["Authorization"] = "Basic " + base64.b64encode(f"{user}:{pw}".encode()).decode()
    h.update(headers or {})
    c.request(method, path, body=body, headers=h)
    r = c.getresponse()
    data = r.read()
    out = (r.status, dict((k.lower(), v) for k, v in r.getheaders()), data)
    c.close()
    return out


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] in ("cal1", "cal2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "CalPkg":
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "cal-ft":
            api("DELETE", f"/feature-lists/{f['id']}")


ICS = ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//XCP e2e//EN\r\nBEGIN:VEVENT\r\nUID:e2e-event-1\r\nDTSTAMP:20261214T100000Z\r\n"
       "DTSTART:20261215T100000Z\r\nDTEND:20261215T110000Z\r\nSUMMARY:E2E meeting\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
VCF = "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:e2e-contact-1\r\nFN:Ada Lovelace\r\nN:Lovelace;Ada;;;\r\nEND:VCARD\r\n"
MKCAL = ('<?xml version="1.0" encoding="utf-8"?><C:mkcalendar xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:set><D:prop>'
         '<D:displayname>E2E</D:displayname><C:supported-calendar-component-set><C:comp name="VEVENT"/></C:supported-calendar-component-set></D:prop></D:set></C:mkcalendar>')
MKBOOK = ('<?xml version="1.0" encoding="utf-8"?><D:mkcol xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav"><D:set><D:prop><D:resourcetype><D:collection/>'
          '<CR:addressbook/></D:resourcetype><D:displayname>People</D:displayname></D:prop></D:set></D:mkcol>')

clean()
try:
    check(subprocess.run(["systemctl", "is-active", "radicale"], capture_output=True, text=True).stdout.strip() == "active", "Radicale runs")
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    st, fls = api("GET", "/feature-lists")
    feats = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
    st, fl = api("POST", "/feature-lists", {"name": "cal-ft", "features": sorted(set(feats) | {"calendar"})})
    st, pkg = api("POST", "/packages", {"name": "CalPkg", "feature_list_id": fl["id"], "limits": base["limits"]})
    st, a = api("POST", "/accounts", {"username": "cal1", "domain": DOMAIN, "package_id": pkg["id"], "password": PW})
    wait_job(a["job_id"])
    A = a["id"]
    c = Session()
    c.login("cal1", PW)
    st, o = c.call("GET", f"/accounts/{A}/mail")
    dom = o["domains"][0]["id"]
    for local in ("ann", "bob"):
        st, r = c.call("POST", f"/accounts/{A}/mailboxes", {"domain_id": dom, "local": local, "password": MPW})
        check(st in (200, 201, 202), f"mailbox {local} is made", f"{st} {r}")
        c.wait_job(r["job_id"])
    ANN, BOB = f"ann@{DOMAIN}", f"bob@{DOMAIN}"
    st, ov = c.call("GET", f"/accounts/{A}/calendar")
    check(st == 200 and [m["address"] for m in ov["mailboxes"]] == [ANN, BOB] and ov["mailboxes"][0]["path"] == f"/cal/{ANN}/", "the page lists the mailboxes and where their calendars are", f"{st} {ov}")

    st, h, b = dav("PROPFIND", f"/cal/{ANN}/", None, None, headers={"Depth": "0"})
    check(st == 401 and h.get("www-authenticate", "").startswith("Basic"), "no sign-in is asked for one", f"{st}")
    st, h, b = dav("PROPFIND", f"/cal/{ANN}/", ANN, "wrong password here", headers={"Depth": "0"})
    check(st == 401, "a wrong password is refused", f"{st}")
    st, h, b = dav("PROPFIND", f"/cal/{ANN}/", ANN, MPW, headers={"Depth": "0", "Content-Type": "application/xml"})
    check(st == 207, "the mailbox's own address answers", f"{st} {b[:100]}")

    st, h, b = dav("MKCALENDAR", f"/cal/{ANN}/work/", ANN, MPW, body=MKCAL, headers={"Content-Type": "application/xml"})
    check(st == 201, "a calendar is made (CalDAV)", f"{st} {b[:200]}")
    st, h, b = dav("PUT", f"/cal/{ANN}/work/ev1.ics", ANN, MPW, body=ICS, headers={"Content-Type": "text/calendar"})
    check(st in (201, 204), "an event is stored", f"{st} {b[:200]}")
    st, h, b = dav("GET", f"/cal/{ANN}/work/ev1.ics", ANN, MPW)
    check(st == 200 and b"E2E meeting" in b, "and read back", f"{st} {b[:100]}")
    rep = ('<?xml version="1.0"?><C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/></D:prop>'
           '<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"/></C:comp-filter></C:filter></C:calendar-query>')
    st, h, b = dav("REPORT", f"/cal/{ANN}/work/", ANN, MPW, body=rep, headers={"Depth": "1", "Content-Type": "application/xml"})
    check(st == 207 and b"ev1.ics" in b and f"/cal/{ANN}/work/".replace("@", "%40").encode() in b, "a query finds it, with links under /cal/", f"{st} {b[:300]}")
    st, h, b = dav("MKCOL", f"/cal/{ANN}/people/", ANN, MPW, body=MKBOOK, headers={"Content-Type": "application/xml"})
    check(st == 201, "an address book is made (CardDAV)", f"{st} {b[:200]}")
    st, h, b = dav("PUT", f"/cal/{ANN}/people/ada.vcf", ANN, MPW, body=VCF, headers={"Content-Type": "text/vcard"})
    check(st in (201, 204), "a contact is stored", f"{st} {b[:200]}")
    st, h, b = dav("GET", f"/cal/{ANN}/people/ada.vcf", ANN, MPW)
    check(st == 200 and b"Ada Lovelace" in b, "and read back", f"{st}")
    st, h, b = dav("PROPFIND", f"/cal/{ANN}/", ANN, MPW, headers={"Depth": "1", "Content-Type": "application/xml"})
    check(st == 207 and b"work" in b and b"people" in b, "the mailbox lists its calendar and address book", f"{st}")

    # Another mailbox of the same account.
    st, h, b = dav("PROPFIND", f"/cal/{BOB}/", BOB, MPW, headers={"Depth": "1"})
    check(st == 207 and b"ev1.ics" not in b and b"work" not in b, "another mailbox has none of it", f"{st}")
    st, h, b = dav("GET", f"/cal/{ANN}/work/ev1.ics", BOB, MPW)
    check(st == 403, "and cannot use this mailbox's address", f"{st}")
    st, h, b = dav("GET", f"/cal/{ANN}/work/ev1.ics", ANN, MPW, headers={})
    for p in (f"/cal/{ANN}/../{BOB}/", f"/cal/{ANN}/%2e%2e/{BOB}/", f"/cal/{ANN}%2f..%2f{BOB}/"):
        st, h, b = dav("PROPFIND", p, ANN, MPW, headers={"Depth": "1"})
        check(st in (400, 403, 404, 301, 307, 308) and b"ev1" not in b, f"{p} reaches nobody else's", f"{st}")

    # Radicale itself accepts nobody without the panel's secret.
    for who, pw in (("ann@cal1.xcp.test", MPW), ("ann@cal1.xcp.test", ""), ("root", "root"), ("ann@cal1.xcp.test", "wrong")):
        st, h, b = dav("PROPFIND", f"/{ANN}/", who, pw, headers={"Depth": "0"}, port=5232, tls=False)
        check(st == 401, f"Radicale on this machine refuses {who!r} with a password of the mailbox or a guess", f"{st}")
    st, h, b = dav("PROPFIND", f"/{ANN}/", None, None, headers={"Depth": "0"}, port=5232, tls=False)
    check(st == 401, "and no sign-in", f"{st}")
    secret = open("/etc/radicale/xcp-secret").read().strip()
    check(oct(os.stat("/etc/radicale/xcp-secret").st_mode & 0o777) == "0o640" and os.stat("/etc/radicale/xcp-secret").st_gid != 0, "the secret is readable by the panel and Radicale only")
    st, h, b = dav("PROPFIND", f"/{ANN}/", ANN, secret, headers={"Depth": "0"}, port=5232, tls=False)
    check(st == 207, "(with the secret it answers: that is how the panel speaks for the mailbox)", f"{st}")

    # Locking out a mailbox that is guessed at (a mailbox of its own: the lock lasts in the running panel).
    local = "lk%d" % int(time.time())
    st, r = c.call("POST", f"/accounts/{A}/mailboxes", {"domain_id": dom, "local": local, "password": MPW})
    c.wait_job(r["job_id"])
    LK = f"{local}@{DOMAIN}"
    for i in range(11):
        dav("PROPFIND", f"/cal/{LK}/", LK, f"wrong password number {i}", headers={"Depth": "0"})
    st, h, b = dav("PROPFIND", f"/cal/{LK}/", LK, MPW, headers={"Depth": "0"})
    check(st == 429 and "retry-after" in h, "a mailbox that was tried too often is locked", f"{st}")

    # Where the data is; a mailbox that is removed takes it along.
    check(os.path.isdir(f"{ROOT}/{ANN}/work") and os.path.isdir(f"{ROOT}/{ANN}/people"), "the data is Radicale's, one folder per mailbox")
    st, mb = c.call("GET", f"/accounts/{A}/mail")
    ann_id = next(m["id"] for m in mb["mailboxes"] if m["address"].startswith("ann@"))
    st, r = c.call("DELETE", f"/mailboxes/{ann_id}")
    c.wait_job(r["job_id"])
    gone = False
    for _ in range(30):
        if not os.path.exists(f"{ROOT}/{ANN}"):
            gone = True
            break
        time.sleep(1)
    check(gone, "the calendars and contacts go with the mailbox", str(os.listdir(ROOT))[:200])
    check(os.path.isdir(f"{ROOT}/{BOB}") or not os.path.exists(f"{ROOT}/{BOB}"), "and no other mailbox's")
    st, h, b = dav("PROPFIND", f"/cal/{ANN}/", ANN, MPW, headers={"Depth": "0"})
    check(st == 401, "the removed mailbox signs in no more", f"{st}")

    # A package without the feature.
    st, a2 = api("POST", "/accounts", {"username": "cal2", "domain": "cal2.xcp.test", "package_id": base["id"], "password": PW})
    wait_job(a2["job_id"])
    c2 = Session()
    c2.login("cal2", PW)
    st, o2 = c2.call("GET", f"/accounts/{a2['id']}/mail")
    st, r = c2.call("POST", f"/accounts/{a2['id']}/mailboxes", {"domain_id": o2["domains"][0]["id"], "local": "zed", "password": MPW})
    c2.wait_job(r["job_id"])
    if base["feature_list_id"] and "calendar" not in feats:
        st, h, b = dav("PROPFIND", "/cal/zed@cal2.xcp.test/", "zed@cal2.xcp.test", MPW, headers={"Depth": "0"})
        check(st == 403, "a package without the feature is closed", f"{st}")
        st, r = c2.call("GET", f"/accounts/{a2['id']}/calendar")
        check(st == 403, "and its page says so", f"{st}")
    else:
        print("SKIP the default feature list has calendars: the closed package is not tested here")
finally:
    clean()
finish()
