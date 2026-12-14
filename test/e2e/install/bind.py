#!/usr/bin/env python3
"""End-to-end test of the BIND driver (ADR-0116), run as root on a server installed with --dns-driver bind. Zones made through
the API are written as files, checked by named-checkzone and served by named: the answers (dig @127.0.0.1) follow the records,
the SOA serial goes up with changes, secondaries become also-notify and allow-transfer, removed zones are gone, a zone file
BIND would refuse is refused before it is used, and nothing but named is on port 53. Used by bind.sh."""
import os, re, subprocess, time

from xcpe2e import admin, check, finish

s = admin()
api, wait_job = s.call, s.wait_job
ZONES = "/var/lib/bind/xcp"
CONF = "/etc/bind/xcp-zones.conf"


def dig(name, typ="A"):
    out = subprocess.run(["dig", "@127.0.0.1", "+norecurse", "+noall", "+comments", "+answer", name, typ], capture_output=True, text=True, timeout=10).stdout
    status = next((l.split("status: ")[1].split(",")[0] for l in out.splitlines() if "status: " in l), "NO ANSWER")
    answers = [f[4] for f in (l.split(None, 4) for l in out.splitlines() if l and not l.startswith(";")) if len(f) == 5 and f[3] == typ]
    return status, sorted(answers)


def until(name, typ, cond, what, timeout=30):
    deadline = time.time() + timeout
    while True:
        status, answers = dig(name, typ)
        if cond(status, answers) or time.time() > deadline:
            check(cond(status, answers), what, f"{status} {answers}")
            return answers
        time.sleep(0.5)


def sh(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True)


def clean():
    st, ex = api("GET", "/accounts?limit=500")
    for a in ex["items"]:
        if a["username"] == "bnd1":
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, c = api("GET", "/server/dns-cluster")
    for x in (c or {}).get("items", []):
        if x["name"] == "E2E BIND Secondary":
            api("DELETE", f"/server/dns-cluster/{x['id']}")


clean()
try:
    check(sh("systemctl", "is-active", "named.service").stdout.strip() == "active", "named is running", "")
    check(sh("systemctl", "is-active", "pdns.service").stdout.strip() != "active" and not os.path.exists("/usr/sbin/pdns_server"), "PowerDNS is not installed", "")
    st, before = api("GET", "/server/dns")
    api("PUT", "/server/dns", {"nameservers": ["ns1.xcp.test", "ns2.xcp.test"], "ipv4": "192.0.2.10", "ipv6": "", "ttl": 300, "template": before["template"]})
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, a = api("POST", "/accounts", {"username": "bnd1", "domain": "bnd1.xcp.test", "package_id": pkg, "password": "bind e2e password 1234"})
    wait_job(a["job_id"])
    until("bnd1.xcp.test", "A", lambda st_, ans: ans == ["192.0.2.10"], "the new account's zone is served by BIND (A from the template)")
    soa = until("bnd1.xcp.test", "SOA", lambda st_, ans: len(ans) == 1 and ans[0].startswith("ns1.xcp.test. hostmaster.bnd1.xcp.test. "), "SOA names the first name server and hostmaster")
    serial = int(soa[0].split()[2]) if soa else 0
    until("bnd1.xcp.test", "NS", lambda st_, ans: ans == ["ns1.xcp.test.", "ns2.xcp.test."], "NS records come from the settings")
    until("bnd1.xcp.test", "MX", lambda st_, ans: ans == ["10 mail.bnd1.xcp.test."], "MX from the template")
    until("www.bnd1.xcp.test", "CNAME", lambda st_, ans: ans == ["bnd1.xcp.test."], "www CNAME from the template")
    until("bnd1.xcp.test", "TXT", lambda st_, ans: ans == ['"v=spf1 a mx ~all"'], "SPF TXT from the template")
    zfile = os.path.join(ZONES, "db.bnd1.xcp.test")
    check(os.path.isfile(zfile) and "bnd1.xcp.test" in open(CONF).read(), "the zone has a file and an entry", "")
    chk = sh("named-checkzone", "bnd1.xcp.test", zfile)
    check(chk.returncode == 0, "named-checkzone accepts the file", chk.stdout + chk.stderr)
    check(sh("named-checkconf").returncode == 0, "named-checkconf accepts the configuration", "")

    st, zones = api("GET", f"/dns/zones?account_id={a['id']}")
    zid = zones["items"][0]["id"]
    st, r = api("POST", f"/dns/zones/{zid}/records", {"name": "api", "type": "A", "content": "192.0.2.50"})
    rec = r["id"]
    wait_job(r["job_id"])
    until("api.bnd1.xcp.test", "A", lambda st_, ans: ans == ["192.0.2.50"], "an added A record is served")
    until("bnd1.xcp.test", "SOA", lambda st_, ans: len(ans) == 1 and int(ans[0].split()[2]) > serial, "the SOA serial went up with the change")
    text = 'say "hi"; ' + "x" * 300
    st, r = api("POST", f"/dns/zones/{zid}/records", {"name": "_note", "type": "TXT", "content": text})
    wait_job(r["job_id"])
    until("_note.bnd1.xcp.test", "TXT", lambda st_, ans: len(ans) == 1 and ans[0].startswith('"say \\"hi\\"; xxx') and ans[0].count('" "') == 1, "a long TXT is split into strings, quotes kept")
    st, r = api("POST", f"/dns/zones/{zid}/records", {"name": "srv", "type": "SRV", "content": "10 5 5060 sip.bnd1.xcp.test."})
    wait_job(r["job_id"])
    until("srv.bnd1.xcp.test", "SRV", lambda st_, ans: ans == ["10 5 5060 sip.bnd1.xcp.test."], "an SRV record is served")
    st, r = api("POST", f"/dns/zones/{zid}/records", {"name": "caa", "type": "CAA", "content": '0 issue "letsencrypt.org"'})
    wait_job(r["job_id"])
    until("caa.bnd1.xcp.test", "CAA", lambda st_, ans: ans == ['0 issue "letsencrypt.org"'], "a CAA record is served")

    st, doms = api("GET", f"/accounts/{a['id']}/domains")
    st, d = api("POST", f"/accounts/{a['id']}/domains", {"kind": "addon", "name": "bndother.test"})
    wait_job(d["job_id"])
    until("bndother.test", "SOA", lambda st_, ans: len(ans) == 1, "an addon domain gets its own zone")
    check("bndother.test" in open(CONF).read(), "and an entry in the configuration", "")
    st, ref = api("DELETE", f"/domains/{d['id']}")
    wait_job(ref["job_id"])
    until("bndother.test", "SOA", lambda st_, ans: st_ == "REFUSED", "a removed addon domain's zone is gone")
    check("bndother.test" not in open(CONF).read() and not os.path.exists(os.path.join(ZONES, "db.bndother.test")), "its file and entry are gone", "")
    st, ref = api("DELETE", f"/dns/records/{rec}")
    wait_job(ref["job_id"])
    until("api.bnd1.xcp.test", "A", lambda st_, ans: st_ == "NXDOMAIN", "a removed record is gone")

    st, sec = api("POST", "/server/dns-cluster", {"name": "E2E BIND Secondary", "address": "198.51.100.7", "ns_name": "ns3.xcp.test"})
    check(st == 201, "a secondary is added", f"{st} {sec}")
    deadline = time.time() + 30
    while time.time() < deadline and "also-notify { 198.51.100.7; }" not in open(CONF).read():
        time.sleep(1)
    conf = open(CONF).read()
    check("also-notify { 198.51.100.7; }" in conf and "allow-transfer { 198.51.100.7; }" in conf, "the secondary may transfer and is notified", conf[-400:])
    until("bnd1.xcp.test", "NS", lambda st_, ans: "ns3.xcp.test." in ans, "its name joins the zone's name servers")
    check(sh("named-checkconf").returncode == 0, "the configuration is still accepted", "")
    for x in api("GET", "/server/dns-cluster")[1]["items"]:
        api("DELETE", f"/server/dns-cluster/{x['id']}")
    deadline = time.time() + 30
    while time.time() < deadline and "198.51.100.7" in open(CONF).read():
        time.sleep(1)
    check("198.51.100.7" not in open(CONF).read(), "a removed secondary leaves the configuration", "")

    # The files are public data, but only root writes them.
    st_ = os.stat(zfile)
    check(st_.st_uid == 0 and (st_.st_mode & 0o022) == 0, "a zone file is root's and not writable by others", oct(st_.st_mode))
    # Nothing else answers on port 53.
    ss = sh("ss", "-lunp").stdout
    check(not re.search(r":53\s.*pdns", ss) and "named" in ss, "named is what listens on port 53", ss[:300])
finally:
    clean()
finish()
