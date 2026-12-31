#!/usr/bin/env python3
"""End-to-end test of the internal services (ADR-0266), run as root on a server where XCP is installed. A hosting
account, and a proxy rule in its .htaccess, cannot reach Redis, Rspamd, the DNS server's API or the panel's own
ports; websites' own services stay open to it; Redis asks for a password; Rspamd still filters, keeps its history
and answers root on its socket; the rules come back after a flush by restarting the unit."""
import json, smtplib, socket, subprocess, time

from xcpe2e import Session, admin, as_user, check, finish, site

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "isolation test password 1234"
USER, DOMAIN = "iso1", "iso1.xcp.test"
SOCK = "/run/rspamd/xcp-controller.sock"


def sh(*args):
    return subprocess.run(args, capture_output=True, text=True, timeout=30)


def listening(port):
    with socket.socket() as s:
        s.settimeout(2)
        return s.connect_ex(("127.0.0.1", port)) == 0


def reach(port, user=USER, host="127.0.0.1"):
    return sh("runuser", "-u", user, "--", "timeout", "4", "bash", "-c", f"exec 3<>/dev/tcp/{host}/{port}").returncode == 0


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"] == USER:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
            wait_job(t["job_id"])


clean()
st, pkgs = api("GET", "/packages")
st, a = api("POST", "/accounts", {"username": USER, "domain": DOMAIN, "package_id": pkgs["items"][0]["id"], "password": PW, "email": "iso1@example.org"})
check(st in (201, 202), "an account is made", f"{st} {a}")
check(wait_job(a["job_id"])["status"] == "succeeded", "it is ready")

for port, what in ((6379, "Redis"), (11332, "Rspamd's proxy"), (11333, "Rspamd's scanner"), (5232, "Radicale"), (8081, "the DNS API"), (880, "the home page"), (881, "the panel's front"), (2444, "mail set-up")):
    if not listening(port):
        print(f"NOTE nothing listens on {port} ({what})")
    check(not reach(port), f"the account cannot reach {what}")
check(not reach(6379, host="::1"), "nor Redis over IPv6")
for port, what in ((3306, "MariaDB"), (25, "the mail server"), (443, "the web server")):
    check(reach(port), f"it still reaches {what}")
check(not listening(11334), "Rspamd's controller has no port")

# Through Apache, which would ask as www-data.
home = f"/home/{USER}/public_html"
as_user(USER, home + "/.htaccess", "RewriteEngine On\nRewriteRule ^s$ http://127.0.0.1:11333/stat [P]\nRewriteRule ^d$ http://127.0.0.1:8081/api [P]\n"
        f"RewriteRule ^u$ unix:{SOCK}|http://localhost/history [P]\n")
for p in ("/s", "/d", "/u"):
    st, body = site(DOMAIN, p)
    check(st >= 400 and "rspamd" not in body.lower().replace("rspamd/xcp", ""), f"a proxy rule in .htaccess gets nothing ({p})", f"{st} {body[:200]}")

check("NOAUTH" in sh("redis-cli", "dbsize").stdout + sh("redis-cli", "dbsize").stderr, "Redis asks for a password")
pw = open("/etc/xcp/secrets/redis-password").read().strip()
check(sh("redis-cli", "--no-auth-warning", "-a", pw, "ping").stdout.strip() == "PONG", "and takes its own")
check(sh("runuser", "-u", USER, "--", "cat", "/etc/rspamd/local.d/redis.conf", "/etc/xcp/redis.conf").stdout == "", "the account cannot read it")


def history():
    r = sh("curl", "-s", "--unix-socket", SOCK, "http://localhost/history")
    try:
        return json.loads(r.stdout)["rows"]
    except (ValueError, KeyError, TypeError):
        return []


subject = f"isolation {time.time()}"
with smtplib.SMTP("127.0.0.1", 25, timeout=60) as s:
    s.sendmail("someone@example.org", ["postmaster@" + socket.getfqdn()], f"From: someone@example.org\r\nTo: x@example.org\r\nSubject: {subject}\r\n\r\nhello\r\n")
for _ in range(20):
    rows = history()
    if any(r.get("subject") == subject for r in rows):
        break
    time.sleep(1)
check(any(r.get("subject") == subject for r in rows), "mail is still filtered, and root reads the history on the socket", str(rows)[:200])
check(sh("runuser", "-u", USER, "--", "curl", "-s", "--unix-socket", SOCK, "http://localhost/history").returncode != 0, "the account cannot open the socket")

sh("nft", "delete", "table", "inet", "xcp_isolation")
check(sh("xcpctl", "doctor").returncode != 0, "doctor reports missing rules")
sh("systemctl", "restart", "xcp-isolation")
check(not reach(5232) and sh("xcpctl", "doctor").returncode == 0, "restarting the unit brings them back")
clean()
finish()
