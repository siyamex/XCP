#!/usr/bin/env python3
"""End-to-end test of the SSL storage (ADM-SSL-03) and the websites' TLS
settings (ADM-SSL-04), run as root on a server where XCP is installed: a
wildcard kept in the storage is installed on two accounts' domains and
served, a domain it does not cover and customers are refused, the modern
profile refuses TLS 1.2, the default HSTS is sent over HTTPS only, OCSP
stapling is accepted, and everything goes back at the end."""
import os, subprocess, tempfile, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "sslstore test password 1234"
tmp = tempfile.mkdtemp()


def sh(*args, stdin=None):
    return subprocess.run(args, capture_output=True, text=True, input=stdin, timeout=60)


def make_wildcard():
    k, c = f"{tmp}/ca.key", f"{tmp}/ca.crt"
    sh("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", k, "-out", c, "-days", "30", "-subj", "/CN=XCP e2e store CA")
    sh("openssl", "req", "-newkey", "rsa:2048", "-nodes", "-keyout", f"{tmp}/w.key", "-out", f"{tmp}/w.csr", "-subj", "/CN=*.sst.test")
    with open(f"{tmp}/ext", "w") as f:
        f.write("subjectAltName=DNS:*.sst.test,DNS:sst.test\n")
    sh("openssl", "x509", "-req", "-in", f"{tmp}/w.csr", "-CA", c, "-CAkey", k, "-CAcreateserial", "-out", f"{tmp}/w.crt", "-days", "20", "-extfile", f"{tmp}/ext")
    return open(f"{tmp}/w.crt").read(), open(f"{tmp}/w.key").read(), open(c).read()


def served_subject(host, *flags):
    r = sh("openssl", "s_client", "-connect", "127.0.0.1:443", "-servername", host, *flags, stdin="")
    return r.returncode, r.stdout + r.stderr


def https_headers(host):
    r = sh("curl", "-sk", "-D", "-", "-o", "/dev/null", "--resolve", f"{host}:443:127.0.0.1", f"https://{host}/")
    return r.stdout.lower()


def http_headers(host):
    r = sh("curl", "-s", "-D", "-", "-o", "/dev/null", "-H", f"Host: {host}", "http://127.0.0.1/")
    return r.stdout.lower()


cert, key, ca = make_wildcard()
check("BEGIN CERTIFICATE" in cert and "PRIVATE KEY" in key, "a wildcard for *.sst.test")

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] in ("sst1", "sst2", "sst3"):
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
accts = {}
for user, dom in (("sst1", "one.sst.test"), ("sst2", "two.sst.test"), ("sst3", "sst3.xcp.test")):
    st, a = api("POST", "/accounts", {"username": user, "domain": dom, "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    st, ds = api("GET", f"/accounts/{a['id']}/domains")
    accts[user] = (a["id"], ds["items"][0]["id"])

# The storage.
for st_old in api("GET", "/server/ssl/store")[1]["items"]:
    if st_old["label"].startswith("e2e "):
        api("DELETE", f"/server/ssl/store/{st_old['id']}")
st, r = api("POST", "/server/ssl/store", {"label": "e2e wildcard", "certificate": cert, "chain": ca, "key": make_wildcard()[1]})
check(st == 400, "a key of another certificate is refused", f"{st} {r}")
st, sc = api("POST", "/server/ssl/store", {"label": "e2e wildcard", "certificate": cert, "chain": ca, "key": key})
check(st == 201 and sc["label"] == "e2e wildcard" and "*.sst.test" in sc["names"], "the admin stores the wildcard", f"{st} {sc}")
matched = sorted(m["domain"] for m in sc["matches"])
check(matched == ["one.sst.test", "two.sst.test"], "it covers the two accounts' domains", str(sc["matches"]))
check("key" not in str(sc).lower().replace("keyid", ""), "the key is never shown")
user = Session()
user.login("sst1", PW)
st, _ = user.call("GET", "/server/ssl/store")
check(st == 403, "customers cannot see the storage", f"{st}")
st, r = api("POST", f"/server/ssl/store/{sc['id']}/install", {"domain_ids": [accts["sst1"][1], accts["sst3"][1]]})
check(st == 400, "a domain it does not cover is refused", f"{st} {r}")
st, r = api("POST", f"/server/ssl/store/{sc['id']}/install", {"domain_ids": [accts["sst1"][1], accts["sst2"][1]]})
check(st == 200 and len(r["installed"]) == 2, "it is installed on both", f"{st} {r}")
for v in r["installed"]:
    wait_job(v["job_id"])
time.sleep(1)
for host in ("one.sst.test", "two.sst.test"):
    rc, out = served_subject(host)
    check("CN = *.sst.test" in out or "CN=*.sst.test" in out, f"{host} serves the wildcard", out[:300])
st, r = api("DELETE", f"/server/ssl/store/{sc['id']}")
check(st == 204, "it is removed from the storage", f"{st}")
rc, out = served_subject("one.sst.test")
check("sst.test" in out, "the domains keep their copy", out[:200])

# TLS settings.
st, before = api("GET", "/server/tls")
check(st == 200 and before["profile"] == "", "the TLS settings are Ubuntu's", str(before))
st, r = api("PUT", "/server/tls", dict(before, profile="old"))
check(st == 400, "an unknown profile is refused", f"{st}")
st, r = api("PUT", "/server/tls", {"profile": "modern", "ocsp_stapling": True, "hsts_max_age_days": 180, "hsts_subdomains": False})
check(st == 200 and r["profile"] == "modern", "the admin sets the modern profile", f"{st} {r}")
conf = open("/etc/apache2/xcp/global.conf").read()
check("SSLProtocol -all +TLSv1.3" in conf and "SSLUseStapling On" in conf, "global.conf has them", conf[-500:])
check(sh("apachectl", "-t").returncode == 0, "Apache accepts them")
time.sleep(1)
rc12, _ = served_subject("one.sst.test", "-tls1_2")
rc13, out13 = served_subject("one.sst.test", "-tls1_3")
check(rc12 != 0 and rc13 == 0, "TLS 1.2 is refused and TLS 1.3 works", f"{rc12} {rc13} {out13[-200:]}")
check("strict-transport-security: max-age=15552000" in https_headers("one.sst.test"), "HTTPS sends the default HSTS", https_headers("one.sst.test"))
check("strict-transport-security" not in http_headers("sst3.xcp.test"), "HTTP does not")
# The web server settings keep the TLS ones.
st, web = api("GET", "/server/web")
st, _ = api("PUT", "/server/web", dict(web, keep_alive_timeout=4))
check("SSLProtocol -all +TLSv1.3" in open("/etc/apache2/xcp/global.conf").read(), "changing the web settings keeps TLS")
api("PUT", "/server/web", web)
st, r = api("PUT", "/server/tls", before)
check(st == 200 and "mod_ssl" not in open("/etc/apache2/xcp/global.conf").read(), "back to Ubuntu's", f"{st}")
for _ in range(20):  # the reload is graceful
    rc12, out12 = served_subject("one.sst.test", "-tls1_2")
    if rc12 == 0:
        break
    time.sleep(0.5)
check(rc12 == 0, "TLS 1.2 works again", out12[-300:])

for user_, (aid, _) in accts.items():
    st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": user_})
    wait_job(t["job_id"])
finish()
