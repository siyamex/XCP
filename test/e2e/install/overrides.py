#!/usr/bin/env python3
"""End-to-end test of the system file editor for config overrides (ADM-SRV-11,
ADR-0090), run as root on a server where XCP is installed: a valid SSH, Dovecot
and PHP override is written and the service really uses it; one the service's
own checker refuses leaves the old file in place and the answer carries the
checker's message; emptying removes the file; the text is not in the audit log;
an unknown target and a customer are refused."""
import os, subprocess

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "overrides test password 1234"
SSH = "/etc/ssh/sshd_config.d/99-xcp-custom.conf"
DOVE = "/etc/dovecot/xcp/99-xcp-custom.conf"


def sh(*cmd):
    return subprocess.run(cmd, capture_output=True, text=True).stdout


def reset():
    for t in ("sshd", "dovecot"):
        api("PUT", f"/server/overrides/{t}", {"content": ""})
    st, r = api("GET", "/server/overrides")
    for o in r.get("items", []):
        if o["id"].startswith("php-") and o["installed"]:
            api("PUT", f"/server/overrides/{o['id']}", {"content": ""})


reset()
st, r = api("GET", "/server/overrides")
items = {o["id"]: o for o in r["items"]}
have_sshd = items["sshd"]["installed"]  # a container may have no SSH server
check(st == 200 and items["dovecot"]["installed"], "the editor lists Dovecot as installed", f"{st} {str(r)[:200]}")
T = "sshd" if have_sshd else "dovecot"
php = [i for i, o in items.items() if i.startswith("php-") and o["installed"]]
check(len(php) >= 1, "and at least one PHP version", str(list(items)))

if have_sshd:
    # SSH.
    st, r = api("PUT", "/server/overrides/sshd", {"content": "ClientAliveInterval 77\nClientAliveCountMax 4"})
    check(st == 200 and "ClientAliveInterval 77" in r["content"], "an SSH override is saved", f"{st} {str(r)[:150]}")
    check(os.path.exists(SSH) and "ClientAliveInterval 77" in open(SSH).read(), "it is in the file")
    check("clientaliveinterval 77" in sh("sshd", "-T"), "and sshd uses it", sh("sshd", "-T")[:80])
    before = open(SSH).read()
    st, r = api("PUT", "/server/overrides/sshd", {"content": "ThisIsNotAnSshdOption yes"})
    check(st == 409 and r.get("code") == "check_failed" and "ThisIsNotAnSshdOption" in str(r), "an option sshd does not know is refused with its message", f"{st} {str(r)[:200]}")
    check(open(SSH).read() == before and "clientaliveinterval 77" in sh("sshd", "-T"), "and the old file stays and works")
    st, r = api("GET", "/server/overrides/sshd")
    check(st == 200 and r["content"].startswith("ClientAliveInterval 77"), "reading it back", f"{st}")

# Dovecot.
st, r = api("PUT", "/server/overrides/dovecot", {"content": "mail_max_userip_connections = 17"})
check(st == 200, "a Dovecot override is saved", f"{st} {str(r)[:150]}")
check("mail_max_userip_connections = 17" in sh("doveconf", "-n"), "and Dovecot uses it", sh("doveconf", "-n")[:80])
st, r = api("PUT", "/server/overrides/dovecot", {"content": "this_setting_does_not_exist = 1"})
check(st == 409 and "this_setting_does_not_exist" in str(r), "an unknown Dovecot setting is refused", f"{st} {str(r)[:200]}")
check("mail_max_userip_connections = 17" in sh("doveconf", "-n"), "and the old one is still in force")

# PHP.
v = php[0]
st, r = api("PUT", f"/server/overrides/{v}", {"content": "memory_limit = 321M"})
check(st == 200, f"a PHP override ({v}) is saved", f"{st} {str(r)[:150]}")
ver = v[4:]
check("memory_limit = 321M" in open(f"/etc/php/{ver}/fpm/conf.d/99-xcp-custom.ini").read(), "it is in the PHP folder")
check(subprocess.run([f"/usr/sbin/php-fpm{ver}", "-t"], capture_output=True).returncode == 0, "and PHP-FPM accepts the configuration")
st, r = api("PUT", f"/server/overrides/{v}", {"content": "[unclosed section"})
check(st in (400, 409), "an ini file that does not parse is refused or at least checked", f"{st} {str(r)[:150]}")
check(subprocess.run([f"/usr/sbin/php-fpm{ver}", "-t"], capture_output=True).returncode == 0, "and PHP-FPM still accepts the configuration")

# Refused.
for what, tid, body in (("an unknown target", "nginx", "x"), ("a path as target", "../../etc/passwd", "x"), ("a control character", "sshd", "a\x00b")):
    st, r = api("PUT", f"/server/overrides/{tid.replace('/', '%2F')}", {"content": body})
    check(st in (400, 404), f"{what} is refused", f"{st}")
st, r = api("PUT", f"/server/overrides/{T}", {"content": "x" * 40000})
check(st in (400, 413), "a text over 32 KiB is refused", f"{st}")

# Audit and access.
st, ev = api("GET", "/audit?action=server.override&limit=20")
check(st == 200 and len(ev["items"]) >= (3 if have_sshd else 2) and "ClientAliveInterval" not in str(ev) and "321M" not in str(ev), "the audit log has the changes and not the text", f"{st}")
cust_pk = next(p for p in api("GET", "/packages")[1]["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "ovr1", "domain": "ovr1.xcp.test", "package_id": cust_pk, "password": PW})
wait_job(a["job_id"])
cust = Session()
cust.login("ovr1", PW)
for method, path in (("GET", "/server/overrides"), ("PUT", "/server/overrides/sshd")):
    st, r = cust.call(method, path, {"content": "x"} if method == "PUT" else None)
    check(st == 403, f"a customer cannot {method} {path}", f"{st}")
api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "ovr1"})

# Emptying removes the files.
reset()
check(not os.path.exists(SSH) and not os.path.exists(DOVE), "emptying removes the files")
if have_sshd:
    check("clientaliveinterval 77" not in sh("sshd", "-T"), "and sshd is back to its own value")
finish()
