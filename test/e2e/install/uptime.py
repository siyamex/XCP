#!/usr/bin/env python3
"""End-to-end test of uptime checks (USR-STAT-06, ADR-0103), run as root on a
server where XCP, Apache, PHP and Postfix are installed. The test domain is
pointed at this server's own address in /etc/hosts. A page that answers is up;
one that answers 503 twice in a row is down and the account's email is queued
a notice with the reason; when it answers again a second one says so; the
minutely job looks without being asked; a domain that points at a loopback
address is refused by the fetcher; a customer sees only its own checks."""
import email, os, subprocess, time
from email.header import decode_header, make_header

from xcpe2e import Session, admin, as_user, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "uptime test password 1234"
ADDR = "owner@remote.invalid"
HOSTS = "/etc/hosts"
NAME = "upt1.xcp.test"
LOOP = "loop.upt1.xcp.test"


def sh(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True)


def own_ip():
    out = sh("ip", "-4", "route", "get", "1.1.1.1").stdout.split()
    return out[out.index("src") + 1] if "src" in out else sh("hostname", "-I").stdout.split()[0]


def set_hosts(lines):
    keep = [l for l in open(HOSTS).read().splitlines() if "xcp-uptime-e2e" not in l]
    open(HOSTS, "w").write("\n".join(keep + [l + " # xcp-uptime-e2e" for l in lines]) + "\n")


def queued(kind_subject, secs=40):
    """Messages in the deferred queue to ADDR whose subject has kind_subject."""
    end = time.time() + secs
    while time.time() < end:
        st, q = api("GET", "/server/mail/queue")
        for m in (q["items"] if st == 200 else []):
            if m["queue"] != "deferred" or not any(r["address"] == ADDR for r in m["recipients"]):
                continue
            raw = sh("postcat", "-q", m["id"]).stdout.split("*** HEADER EXTRACTED")[0]
            msg = email.message_from_string(raw[raw.find("Received:") if "Received:" in raw else 0:])
            text = str(make_header(decode_header(msg.get("Subject", "")))) + "\n" + (msg.get_payload(decode=True) or b"").decode("utf-8", "replace")
            if kind_subject in text:
                return text
        time.sleep(2)
    return ""


def calm():
    """The minutely job looks at second 0; keep the looks of this test out of its way."""
    while not 4 <= time.time() % 60 <= 28:
        time.sleep(0.5)


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("upt"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    sh("postsuper", "-d", "ALL", "deferred")
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("UptPkg", "UptNo"):
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] in ("upt-ft", "upt-ft0"):
            api("DELETE", f"/feature-lists/{f['id']}")


clean()
ip = own_ip()
set_hosts([f"{ip} {NAME}", f"127.0.0.1 {LOOP}"])
sh("postconf", "-e", "defer_transports = smtp")
sh("postfix", "reload")
try:
    st, pk = api("GET", "/packages")
    base = next(p for p in pk["items"] if p["name"] == "Default")
    st, fls = api("GET", "/feature-lists")
    feats = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
    st, fl = api("POST", "/feature-lists", {"name": "upt-ft", "features": sorted(set(feats) | {"uptime"})})
    check(st == 201, "a feature list with the uptime feature", f"{st} {fl}")
    st, fl0 = api("POST", "/feature-lists", {"name": "upt-ft0", "features": sorted(set(feats) - {"uptime"})})
    st, pkg0 = api("POST", "/packages", {"name": "UptNo", "feature_list_id": fl0["id"], "limits": base["limits"]})
    st, pkg_ = api("POST", "/packages", {"name": "UptPkg", "feature_list_id": fl["id"], "limits": base["limits"]})
    pkg = pkg_["id"]
    st, a = api("POST", "/accounts", {"username": "upt1", "domain": NAME, "package_id": pkg, "password": PW, "email": ADDR})
    check(st in (200, 201, 202), "an account with an email address is made", f"{st} {a}")
    wait_job(a["job_id"])
    acct = a["id"]
    sh("postsuper", "-d", "ALL", "deferred")
    as_user("upt1", "/home/upt1/public_html/health.php",
            "<?php if (file_exists('/home/upt1/down')) { http_response_code(503); echo 'down'; } else { echo 'fine'; }\n")
    cust = Session()
    cust.login("upt1", PW)
    st, doms = cust.call("GET", f"/accounts/{acct}/domains")
    dom = next(d for d in doms["items"] if d["name"] == NAME)["id"]

    st, r = cust.call("GET", f"/accounts/{acct}/uptime")
    check(st == 200 and r["items"] == [] and r["max"] == 5, "nothing is watched at first", f"{st} {r}")
    st, r = cust.call("POST", f"/accounts/{acct}/uptime", {"domain_id": dom, "path": "no-slash"})
    check(st == 400, "a path without a slash is refused", f"{st} {r}")
    st, c = cust.call("POST", f"/accounts/{acct}/uptime", {"domain_id": dom, "path": "/health.php"})
    check(st == 201 and c["state"] == "unknown" and c["path"] == "/health.php", "a page is watched", f"{st} {c}")
    cid = c["id"]
    st, r = cust.call("POST", f"/accounts/{acct}/uptime", {"domain_id": dom})
    check(st == 409 and r.get("code") == "exists", "the same domain twice is refused", f"{st} {r}")

    # A good look.
    calm()
    st, c = cust.call("POST", f"/accounts/{acct}/uptime/{cid}/run")
    check(st == 200 and c["state"] == "up" and c["last_status"] == 200 and c["uptime_24h"] == 100, "a look finds it answering", f"{st} {c}")
    check(not queued("not answering", 3), "and sends no mail")

    # Down: two looks.
    open("/home/upt1/down", "w").close()
    os.chown("/home/upt1/down", int(sh("id", "-u", "upt1").stdout), int(sh("id", "-g", "upt1").stdout))
    st, c = cust.call("POST", f"/accounts/{acct}/uptime/{cid}/run")
    check(st == 200 and c["state"] == "up" and c["last_status"] == 503, "one failure does not make it down", f"{st} {c}")
    st, c = cust.call("POST", f"/accounts/{acct}/uptime/{cid}/run")
    check(st == 200 and c["state"] == "down" and c["down_since"] and "503" in c["last_error"], "the second does", f"{st} {c}")
    text = queued(f"{NAME} is not answering")
    check(bool(text) and "503" in text and f"http://{NAME}/health.php" in text, "and mail says what was seen", repr(text[-300:]))
    sh("postsuper", "-d", "ALL", "deferred")
    st, c = cust.call("POST", f"/accounts/{acct}/uptime/{cid}/run")
    check(c["state"] == "down", "still down")
    check(not queued("not answering", 3), "and no second mail while it stays down")

    # Up again.
    os.remove("/home/upt1/down")
    st, c = cust.call("POST", f"/accounts/{acct}/uptime/{cid}/run")
    check(st == 200 and c["state"] == "up" and not c.get("down_since"), "answering again", f"{st} {c}")
    text = queued(f"{NAME} answers again")
    check(bool(text) and "not available for" in text, "and mail says so", repr(text[-300:]))
    st, s = cust.call("GET", f"/accounts/{acct}/uptime/{cid}/samples?hours=1")
    oks = [x["ok"] for x in s["items"]]
    check(st == 200 and len(oks) >= 5 and oks[0] and not all(oks), "the looks are kept", f"{st} {s}")
    st, c = cust.call("GET", f"/accounts/{acct}/uptime")
    one = c["items"][0]
    check(0 < one["uptime_24h"] < 100 and one["avg_ms_24h"] >= 0, "with the share of good looks", f"{one}")

    # The minutely job looks by itself.
    before = one["last_at"]
    end = time.time() + 150
    while time.time() < end:
        st, c = cust.call("GET", f"/accounts/{acct}/uptime")
        if c["items"][0]["last_at"] != before:
            break
        time.sleep(5)
    check(c["items"][0]["last_at"] != before, "the job looks without being asked", f"{before} -> {c['items'][0]['last_at']}")

    # Pausing.
    st, c = cust.call("PUT", f"/accounts/{acct}/uptime/{cid}", {"enabled": False})
    check(st == 200 and not c["enabled"] and c["state"] == "unknown", "pausing resets the state", f"{st} {c}")
    last = c["last_at"]
    time.sleep(70)
    st, c = cust.call("GET", f"/accounts/{acct}/uptime")
    check(c["items"][0]["last_at"] == last, "and the job leaves it alone")
    st, c = cust.call("PUT", f"/accounts/{acct}/uptime/{cid}", {"enabled": True, "path": "/"})
    check(st == 200 and c["path"] == "/", "resuming with another path", f"{st} {c}")

    # A name that points to an inner address is not fetched.
    st, ad = cust.call("POST", f"/accounts/{acct}/domains", {"kind": "sub", "name": "loop", "parent_id": dom})
    if st in (200, 201, 202):
        if ad.get("job_id"):
            wait_job(ad["job_id"])
        st, doms = cust.call("GET", f"/accounts/{acct}/domains")
        lid = next(d for d in doms["items"] if d["name"] == LOOP)["id"]
        st, c2 = cust.call("POST", f"/accounts/{acct}/uptime", {"domain_id": lid})
        st, c2 = cust.call("POST", f"/accounts/{acct}/uptime/{c2['id']}/run")
        check(st == 200 and c2["last_status"] == 0 and "not a public address" in c2["last_error"], "a name that points to 127.0.0.1 is refused", f"{st} {c2}")
    else:
        check(False, "a subdomain for the loopback test", f"{st} {ad}")

    # Others.
    st, o = api("POST", "/accounts", {"username": "upt2", "domain": "upt2.xcp.test", "package_id": pkg, "password": PW})
    wait_job(o["job_id"])
    st, n = api("POST", "/accounts", {"username": "upt3", "domain": "upt3.xcp.test", "package_id": pkg0["id"], "password": PW})
    wait_job(n["job_id"])
    nofeat = Session()
    nofeat.login("upt3", PW)
    st, r = nofeat.call("GET", f"/accounts/{n['id']}/uptime")
    check(st == 403, "a package without the feature has no uptime checks", f"{st}")
    other = Session()
    other.login("upt2", PW)
    st, r = other.call("GET", f"/accounts/{acct}/uptime")
    check(st == 404, "another customer sees nothing", f"{st}")
    st, r = other.call("DELETE", f"/accounts/{o['id']}/uptime/{cid}")
    check(st == 404, "nor deletes it through its own account", f"{st}")
    st, r = api("GET", f"/accounts/{acct}/uptime")
    check(st == 200 and len(r["items"]) >= 1, "the admin sees the account's checks", f"{st}")
    st, r = cust.call("DELETE", f"/accounts/{acct}/uptime/{cid}")
    check(st == 204, "the customer stops watching", f"{st}")
    st, r = cust.call("GET", f"/accounts/{acct}/uptime/{cid}/samples")
    check(st == 404, "and the looks are gone", f"{st}")
finally:
    sh("postconf", "-X", "defer_transports")
    sh("postfix", "reload")
    set_hosts([])
    if os.path.exists("/home/upt1/down"):
        os.remove("/home/upt1/down")
    clean()
finish()
