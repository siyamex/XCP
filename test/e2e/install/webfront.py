#!/usr/bin/env python3
"""End-to-end test of Nginx in front of Apache (ADM-WEB-01), run as root on a
server where XCP is installed: Nginx is installed but off; switched on, it
answers on the server's address for HTTP and HTTPS (with the site's own
certificate, by SNI) while Apache listens on the loopback only and logs the
client's address; a site's new certificate reaches Nginx; switched off,
Apache answers alone again."""
import json, socket, ssl, subprocess, time, urllib.request

from xcpe2e import admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "web front test password 1234"
DOMAIN = "front1.xcp.test"


def server_ip():
    out = subprocess.run(["hostname", "-I"], capture_output=True, text=True).stdout.split()
    return next(a for a in out if ":" not in a and not a.startswith("127."))


def listening(port):
    return subprocess.run(["ss", "-ltnpH", f"sport = :{port}"], capture_output=True, text=True).stdout


def http(ip, host, path="/"):
    req = urllib.request.Request(f"http://{ip}{path}", headers={"Host": host})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, dict(r.headers), r.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        return e.code, dict(e.headers), e.read().decode(errors="replace")


def tls_subject(ip, host):
    ctx = ssl.create_default_context()
    ctx.check_hostname, ctx.verify_mode = False, ssl.CERT_NONE
    with socket.create_connection((ip, 443), timeout=10) as s:
        with ctx.wrap_socket(s, server_hostname=host) as t:
            der = t.getpeercert(binary_form=True)
            t.sendall(f"GET / HTTP/1.1\r\nHost: {host}\r\nConnection: close\r\n\r\n".encode())
            body = b""
            while chunk := t.recv(65536):
                body += chunk
    pem = ssl.DER_cert_to_PEM_cert(der)
    subj = subprocess.run(["openssl", "x509", "-noout", "-subject"], input=pem, capture_output=True, text=True).stdout
    return subj, body.decode(errors="replace")


ip = server_ip()
st, f = api("GET", "/server/web/front")
check(st == 200 and f["mode"] == "apache" and f["nginx_installed"], "Nginx is installed and Apache answers alone", str(f))
check(f["nginx_state"] != "active", "Nginx is off")

st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "front1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "front1"})
        wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, acct = api("POST", "/accounts", {"username": "front1", "domain": DOMAIN, "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
wait_job(acct["job_id"])
st, doms = api("GET", f"/accounts/{acct['id']}/ssl")
dom = doms["items"][0]
st, r = api("POST", f"/domains/{dom['domain_id']}/certificate/self-signed", {"days": 30})
check(st in (200, 202), "the site gets a self-signed certificate", f"{st} {r}")
if r.get("job_id"):
    wait_job(r["job_id"])

try:
    st, f = api("PUT", "/server/web/front", {"mode": "nginx"})
    check(st == 200 and f["mode"] == "nginx" and f["nginx_state"] == "active", "Nginx goes in front", f"{st} {f}")
    time.sleep(1)
    l80 = listening(80)
    check("127.0.0.1:80" in l80 and "apache2" in l80 and f"{ip}:80" in l80 and "nginx" in l80, "Apache on the loopback, Nginx on the address", l80)
    st, hdr, body = http(ip, DOMAIN)
    check(st == 200 and "front1.xcp.test</b> is hosted" in body and hdr.get("Server", "").startswith("nginx"), "HTTP goes through Nginx to the site", f"{st} {hdr.get('Server')} {body[:120]}")
    subj, body = tls_subject(ip, DOMAIN)
    check(DOMAIN in subj and "is hosted" in body, "HTTPS ends at Nginx with the site's certificate", subj + body[:200])
    log = open("/var/log/apache2/xcp/front1.access.log").read().splitlines()
    check(log and f" {ip} " in log[-1] and " 127.0.0.1 " not in log[-1], "Apache logs the client's address", log[-1] if log else "")
    conf = open("/etc/nginx/conf.d/xcp-front.conf").read()
    check(f"server_name {DOMAIN} www.{DOMAIN};" in conf, "Nginx has the site's certificate", conf[-500:])

    # A new site with a certificate reaches Nginx when it is applied.
    st, add = api("POST", f"/accounts/{acct['id']}/domains", {"kind": "addon", "name": "front2.xcp.test"})
    wait_job(add["job_id"])
    st, doms = api("GET", f"/accounts/{acct['id']}/ssl")
    d2 = next(x for x in doms["items"] if x["domain"] == "front2.xcp.test")
    st, r = api("POST", f"/domains/{d2['domain_id']}/certificate/self-signed", {"days": 30})
    if r.get("job_id"):
        wait_job(r["job_id"])
    for _ in range(30):
        if "front2.xcp.test" in open("/etc/nginx/conf.d/xcp-front.conf").read():
            break
        time.sleep(0.5)
    subj, _ = tls_subject(ip, "front2.xcp.test")
    check("front2.xcp.test" in subj, "a new site's certificate reaches Nginx", subj)
finally:
    st, f = api("PUT", "/server/web/front", {"mode": "apache"})
check(st == 200 and f["mode"] == "apache" and f["nginx_state"] != "active", "back to Apache alone", f"{st} {f}")
time.sleep(1)
l80 = listening(80)
check("apache2" in l80 and "nginx" not in l80 and ("0.0.0.0:80" in l80 or "*:80" in l80), "Apache listens on every address again", l80)
st, hdr, body = http(ip, DOMAIN)
check(st == 200 and hdr.get("Server", "").startswith("Apache"), "and answers", f"{st} {hdr.get('Server')}")

st, t = api("POST", f"/accounts/{acct['id']}/terminate", {"confirm": "front1"})
wait_job(t["job_id"])
finish()
