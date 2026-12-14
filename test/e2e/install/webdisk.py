#!/usr/bin/env python3
"""End-to-end test of Web Disk (USR-FILE-07, ADR-0110), run as root on a server where XCP is installed. A
customer makes WebDAV logins; a client signs in with basic authentication at /dav/<account>.<name>/ and
lists, reads, writes, makes folders, moves, copies and deletes in the login's folder as the account's own
user. Nothing outside the folder is reachable (not through .., not through a link inside it), a delete goes to
the trash, a read-only or switched-off login changes nothing, a wrong password locks the login for a while,
another login's address is refused, and the password is checked fresh after a change."""
import http.client, os, pwd, sqlite3, ssl, subprocess, time, base64, re, xml.etree.ElementTree as ET

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "web disk e2e account password 1234"
DPW = "A long enough Web Disk password 42"
ctx = ssl.create_default_context(cafile="/etc/xcp/ssl/panel.crt")


def dav(method, path, login, pw, body=None, headers=None):
    c = http.client.HTTPSConnection("127.0.0.1", 2443, context=ctx, timeout=20)
    h = {"Host": "127.0.0.1:2443"}
    if login:
        h["Authorization"] = "Basic " + base64.b64encode(f"{login}:{pw}".encode()).decode()
    h.update(headers or {})
    c.request(method, path, body=body, headers=h)
    r = c.getresponse()
    data = r.read()
    out = (r.status, dict((k.lower(), v) for k, v in r.getheaders()), data)
    c.close()
    return out


def names(xml):
    ns = {"d": "DAV:"}
    return sorted(re.sub(r"/+$", "", x.text).rsplit("/", 1)[-1] for x in ET.fromstring(xml).iterfind(".//d:href", ns))


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] in ("wdz1", "wdz2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "WdPkg":
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "wd-ft":
            api("DELETE", f"/feature-lists/{f['id']}")


clean()
try:
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    st, fls = api("GET", "/feature-lists")
    feats = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
    st, fl = api("POST", "/feature-lists", {"name": "wd-ft", "features": sorted(set(feats) | {"webdisk"})})
    check(st == 201, "a feature list with Web Disk", f"{st} {fl}")
    st, pkg = api("POST", "/packages", {"name": "WdPkg", "feature_list_id": fl["id"], "limits": base["limits"]})
    ids = {}
    sess = {}
    for name, package in (("wdz1", pkg["id"]), ("wdz2", pkg["id"])):
        st, a = api("POST", "/accounts", {"username": name, "domain": f"{name}.xcp.test", "package_id": package, "password": PW})
        wait_job(a["job_id"])
        ids[name] = a["id"]
        s = Session()
        s.login(name, PW)
        sess[name] = s
    A = ids["wdz1"]
    home = "/home/wdz1"
    for d in ("documents", "documents/sub"):
        subprocess.run(["runuser", "-u", "wdz1", "--", "mkdir", "-p", f"{home}/{d}"], check=True)
    as_user("wdz1", f"{home}/documents/a.txt", "hello a\n")
    as_user("wdz1", f"{home}/documents/sub/b.txt", "bee\n")
    as_user("wdz1", f"{home}/secret.txt", "the whole home\n")
    subprocess.run(["runuser", "-u", "wdz1", "--", "ln", "-sf", "/etc/passwd", f"{home}/documents/passwd-link"], check=True)
    subprocess.run(["runuser", "-u", "wdz1", "--", "ln", "-sfn", home, f"{home}/documents/home-link"], check=True)

    c = sess["wdz1"]
    st, r = c.call("POST", f"/accounts/{A}/webdisk", {"name": "docs", "password": "short"})
    check(st == 400, "a weak password is refused", f"{st} {r}")
    st, r = c.call("POST", f"/accounts/{A}/webdisk", {"name": "docs", "password": DPW, "folder": "../etc"})
    check(st == 400, "a folder outside the home is refused", f"{st} {r}")
    st, r = c.call("POST", f"/accounts/{A}/webdisk", {"name": "docs", "password": DPW, "folder": "nope"})
    check(st == 400, "a folder that does not exist is refused", f"{st} {r}")
    st, u = c.call("POST", f"/accounts/{A}/webdisk", {"name": "docs", "password": DPW, "folder": "documents"})
    check(st == 201 and u["login"] == "wdz1.docs" and DPW not in str(u), "a login is made for a folder", f"{st} {u}")
    st, ro = c.call("POST", f"/accounts/{A}/webdisk", {"name": "viewer", "password": DPW, "folder": "documents", "read_only": True})
    st, lk = c.call("POST", f"/accounts/{A}/webdisk", {"name": "locky", "password": DPW, "folder": "documents"})
    L = "wdz1.docs"
    B = f"/dav/{L}"

    st, h, b = dav("PROPFIND", B + "/", None, None, headers={"Depth": "1"})
    check(st == 401 and h.get("www-authenticate", "").startswith("Basic"), "no sign-in is asked for one", f"{st}")
    st, h, b = dav("PROPFIND", B + "/", L, "wrong password here", headers={"Depth": "1"})
    check(st == 401, "a wrong password is refused", f"{st}")
    st, h, b = dav("PROPFIND", B + "/", L, DPW, headers={"Depth": "1"})
    n = names(b) if st == 207 else []
    check(st == 207 and "a.txt" in n and "sub" in n and "secret.txt" not in n, "the folder is listed, and only the folder", f"{st} {n}")
    check("passwd-link" not in n and "home-link" not in n, "links are not listed", str(n))
    st, h, b = dav("PROPFIND", B + "/", L, DPW, headers={"Depth": "infinity"})
    check(st == 403, "a listing of everything below is refused", f"{st}")
    st, h, b = dav("GET", B + "/a.txt", L, DPW)
    check(st == 200 and b == b"hello a\n", "a file is read", f"{st} {b[:40]}")
    st, h, b = dav("GET", B + "/a.txt", L, DPW, headers={"Range": "bytes=1-3"})
    check(st == 206 and b == b"ell", "a range is read", f"{st} {b}")
    for p in ("/../secret.txt", "/%2e%2e/secret.txt", "/sub/../../secret.txt", "/passwd-link", "/home-link/secret.txt"):
        st, h, b = dav("GET", B + p, L, DPW)
        check(b"whole home" not in b and b"root:" not in b and st != 200, f"{p} reaches nothing outside the folder", f"{st} {b[:40]}")

    st, h, b = dav("PUT", B + "/new.txt", L, DPW, body=b"fresh bytes\n")
    check(st == 201 and open(f"{home}/documents/new.txt", "rb").read() == b"fresh bytes\n", "a file is written", f"{st}")
    check(os.stat(f"{home}/documents/new.txt").st_uid == pwd.getpwnam("wdz1").pw_uid, "as the account's own user")
    st, h, b = dav("PUT", B + "/new.txt", L, DPW, body=b"replaced\n")
    check(st in (201, 204) and open(f"{home}/documents/new.txt", "rb").read() == b"replaced\n", "and replaced", f"{st}")
    st, h, b = dav("PUT", B + "/nofolder/x.txt", L, DPW, body=b"x")
    check(st == 409, "a write into a missing folder is refused", f"{st}")
    big = os.urandom(3_000_000)
    st, h, b = dav("PUT", B + "/sub/big.bin", L, DPW, body=big)
    check(st == 201 and open(f"{home}/documents/sub/big.bin", "rb").read() == big, "a larger file arrives whole", f"{st}")
    st, h, b = dav("GET", B + "/sub/big.bin", L, DPW)
    check(st == 200 and b == big, "and comes back whole", f"{st} {len(b)}")
    st, h, b = dav("MKCOL", B + "/made", L, DPW)
    check(st == 201 and os.path.isdir(f"{home}/documents/made"), "a folder is made", f"{st}")
    st, h, b = dav("MOVE", B + "/new.txt", L, DPW, headers={"Destination": f"https://127.0.0.1:2443{B}/made/moved.txt"})
    check(st == 201 and os.path.exists(f"{home}/documents/made/moved.txt") and not os.path.exists(f"{home}/documents/new.txt"), "a file is moved", f"{st}")
    st, h, b = dav("COPY", B + "/a.txt", L, DPW, headers={"Destination": f"https://127.0.0.1:2443{B}/made/copy.txt"})
    check(st == 201 and open(f"{home}/documents/made/copy.txt").read() == "hello a\n" and os.path.exists(f"{home}/documents/a.txt"), "a file is copied", f"{st}")
    st, h, b = dav("COPY", B + "/a.txt", L, DPW, headers={"Destination": "https://127.0.0.1:2443/dav/wdz1.viewer/x.txt"})
    check(st >= 400, "a copy into another login's address is refused", f"{st}")
    st, h, b = dav("DELETE", B + "/made", L, DPW)
    check(st == 204 and not os.path.exists(f"{home}/documents/made"), "a folder is deleted", f"{st}")
    st, tr = c.call("GET", f"/accounts/{A}/files/trash")
    check(st == 200 and "made" in str(tr), "into the trash, where the file manager can bring it back", f"{st} {str(tr)[:200]}")
    st, h, b = dav("DELETE", B + "/", L, DPW)
    check(st >= 400 and os.path.isdir(f"{home}/documents"), "the login's own folder cannot be deleted", f"{st}")
    check(os.path.exists(f"{home}/secret.txt") and os.path.exists("/etc/passwd"), "nothing outside was touched")

    # A read-only login, and one switched off.
    R = "wdz1.viewer"
    st, h, b = dav("GET", f"/dav/{R}/a.txt", R, DPW)
    check(st == 200, "a read-only login reads", f"{st}")
    for m in ("PUT", "MKCOL", "DELETE"):
        st, h, b = dav(m, f"/dav/{R}/z.txt", R, DPW, body=b"x" if m == "PUT" else None)
        check(st == 403, f"and cannot {m}", f"{st}")
    check(not os.path.exists(f"{home}/documents/z.txt"), "nothing was written")
    st, r = c.call("PUT", f"/accounts/{A}/webdisk/{ro['id']}", {"enabled": False})
    st, h, b = dav("GET", f"/dav/{R}/a.txt", R, DPW)
    check(st == 403, "a login switched off is refused", f"{st}")
    st, r = c.call("PUT", f"/accounts/{A}/webdisk/{ro['id']}", {"enabled": True, "read_only": False})
    st, h, b = dav("PUT", f"/dav/{R}/rw.txt", R, DPW, body=b"x")
    check(st == 201, "and allowed to write once the switch is off", f"{st}")

    # A changed password ends the old one at once.
    NPW = "Another long Web Disk password 77"
    st, r = c.call("PUT", f"/accounts/{A}/webdisk/{u['id']}", {"password": NPW})
    st, h, b = dav("GET", B + "/a.txt", L, DPW)
    check(st == 401, "the old password stops working", f"{st}")
    st, h, b = dav("GET", B + "/a.txt", L, NPW)
    check(st == 200, "the new one works", f"{st}")

    # Another account's login, and the address of another login.
    st, r = sess["wdz2"].call("POST", f"/accounts/{ids['wdz2']}/webdisk", {"name": "docs", "password": DPW})
    st, h, b = dav("GET", "/dav/wdz2.docs/a.txt", "wdz2.docs", DPW)
    check(st == 404, "another account's login sees none of these files", f"{st}")
    st, h, b = dav("GET", B + "/a.txt", "wdz2.docs", DPW)
    check(st == 403, "and cannot use this login's address", f"{st}")
    st, r = sess["wdz2"].call("GET", f"/accounts/{A}/webdisk")
    check(st == 404, "nor read the list of logins", f"{st}")

    # Ten wrong passwords lock a login.
    LK = "wdz1.locky"
    for i in range(11):
        dav("GET", f"/dav/{LK}/a.txt", LK, f"wrong password number {i}")
    st, h, b = dav("GET", f"/dav/{LK}/a.txt", LK, DPW)
    check(st == 429 and "retry-after" in h, "a login that was tried too often is locked, even for its own password", f"{st}")

    # Audit and the list.
    st, lst = c.call("GET", f"/accounts/{A}/webdisk")
    check(st == 200 and len(lst["users"]) == 3 and any(x["last_used_at"] for x in lst["users"]) and DPW not in str(lst), "the list shows the logins and when they were used", f"{st}")
    db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
    n = db.execute("SELECT COUNT(*) FROM audit_events WHERE actor_id LIKE 'webdisk:%' AND action IN ('files.upload', 'files.trash', 'files.rename', 'files.mkdir')").fetchone()[0]
    leaked = db.execute("SELECT COUNT(*) FROM audit_events WHERE details LIKE ?", ("%" + DPW + "%",)).fetchone()[0]
    db.close()
    check(n >= 4 and leaked == 0, "what a login did is in the audit log, as the login, with no password", f"{n} entries, {leaked} with a password")
    st, r = c.call("DELETE", f"/accounts/{A}/webdisk/{u['id']}")
    check(st == 204, "a login is removed", f"{st}")
    st, h, b = dav("GET", B + "/a.txt", L, NPW)
    check(st == 401, "and signs in no more", f"{st}")
finally:
    clean()
finish()
