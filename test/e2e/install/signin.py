#!/usr/bin/env python3
"""End-to-end test of a reseller's sign-in tools for its customers
(RSL-ACC-06), run as root on a server where XCP is installed: it sees the
customer's 2FA, resets it, and makes it choose a new password; another
reseller cannot."""
import base64, hashlib, hmac, struct, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "signin test password 1234"
NO_LIMITS = {"max_accounts": None, "disk_mb": None, "bandwidth_mb": None, "oversell_disk": False, "oversell_bandwidth": False}


def totp(secret_b32, at=None):
    key = base64.b32decode(secret_b32 + "=" * (-len(secret_b32) % 8))
    mac = hmac.new(key, struct.pack(">Q", int((at or time.time()) // 30)), hashlib.sha1).digest()
    o = mac[-1] & 15
    return "%06d" % ((struct.unpack(">I", mac[o:o + 4])[0] & 0x7FFFFFFF) % 1000000)


def reseller(name):
    st, rs = api("GET", "/resellers")
    if not any(r["username"] == name for r in rs["items"]):
        st, r = api("POST", "/resellers", {"username": name, "password": PW, "email": name + "@example.test", "limits": NO_LIMITS})
        check(st == 201, f"reseller {name}", f"{st} {r}")
    s = Session()
    s.login(name, PW)
    return s


r1, r2 = reseller("sir1"), reseller("sir2")
st, existing = api("GET", "/accounts")
for a in existing["items"]:
    if a["username"] == "sic1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "sic1"})
        wait_job(t["job_id"])
st, fl = r1.call("GET", "/feature-lists")
st, pk = r1.call("GET", "/packages")
pkg = next((p for p in pk["items"] if p["name"] == "SignIn"), None)
if not pkg:
    limits = {k: None for k in ("disk_mb", "inodes", "bandwidth_mb", "addon_domains", "subdomains", "aliases", "mailboxes", "mailbox_mb", "forwarders", "mail_per_hour", "databases", "db_users", "ftp_accounts", "cron_jobs", "cpu_percent", "memory_mb", "processes", "io_mbps")}
    limits.update({"shell": "none", "php_versions": [], "dedicated_ip": False})
    st, pkg = r1.call("POST", "/packages", {"name": "SignIn", "feature_list_id": fl["items"][0]["id"], "limits": limits})
st, a = r1.call("POST", "/accounts", {"username": "sic1", "domain": "sic1.xcp.test", "package_id": pkg["id"], "password": PW})
check(st == 202, "the reseller creates a customer", f"{st} {a}")
wait_job(a["job_id"])
aid = a["id"]

# The customer turns 2FA on.
cust = Session()
cust.login("sic1", PW)
st, setup = cust.call("POST", "/me/2fa/setup")
st, codes = cust.call("POST", "/me/2fa/confirm", {"code": totp(setup["secret"])})
check(st == 200, "the customer turns 2FA on", f"{st} {codes}")
st, s = r1.call("GET", f"/accounts/{aid}/sign-in")
check(st == 200 and s["totp"] and s["recovery_codes"] > 0 and not s["must_change_password"] and s["last_login_at"], "the reseller sees the customer's 2FA", f"{st} {s}")

# Another reseller cannot see or change it.
st, _ = r2.call("GET", f"/accounts/{aid}/sign-in")
check(st == 404, "another reseller cannot see it", f"{st}")
st, _ = r2.call("POST", f"/accounts/{aid}/sign-in/reset-2fa")
check(st == 404, "nor reset it", f"{st}")
st, _ = cust.call("POST", f"/accounts/{aid}/sign-in/reset-2fa")
check(st == 403, "nor can the customer itself", f"{st}")

# Reset: the customer is signed out and signs in with the password alone.
st, _ = r1.call("POST", f"/accounts/{aid}/sign-in/reset-2fa")
check(st == 204, "the reseller resets the customer's 2FA", f"{st}")
st, _ = cust.call("GET", "/me")
check(st == 401, "the customer was signed out", f"{st}")
st, res = Session().call("POST", "/auth/login", {"username": "sic1", "password": PW})
check(st == 200 and not res.get("mfa_required"), "the customer signs in without 2FA", f"{st} {res}")
st, s = r1.call("GET", f"/accounts/{aid}/sign-in")
check(not s["totp"] and s["recovery_codes"] == 0 and s["passkeys"] == 0, "2FA is off", str(s))

# A forced password change keeps the password but blocks the panel until changed.
cust = Session()
cust.login("sic1", PW)
st, _ = r1.call("POST", f"/accounts/{aid}/sign-in/require-password-change")
check(st == 204, "the reseller requires a new password", f"{st}")
st, _ = cust.call("GET", "/me")
check(st == 401, "the customer was signed out again", f"{st}")
cust = Session()
st, res = cust.call("POST", "/auth/login", {"username": "sic1", "password": PW})
cust.csrf = (res or {}).get("csrf_token", "")
check(st == 200 and res["must_change_password"], "the old password works but a change is required", f"{st} {res}")
st, _ = cust.call("GET", "/dns/zones")
check(st == 403, "the panel is closed until then", f"{st}")
st, s = r1.call("GET", f"/accounts/{aid}/sign-in")
check(s["must_change_password"], "the reseller sees it pending", str(s))
st, r = api("GET", f"/audit?account_id={aid}&action=account.")
acts = {e["action"] for e in r["items"]}
check({"account.2fa_reset", "account.password_change_required"} <= acts, "both are in the audit log", str(acts))

st, t = api("POST", f"/accounts/{aid}/terminate", {"confirm": "sic1"})
wait_job(t["job_id"])
finish()
