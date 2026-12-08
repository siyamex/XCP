#!/usr/bin/env python3
"""End-to-end test of turning an addon domain into an account of its own
(ADM-ACC-17, ADR-0096), run as root on a server where XCP is installed: the
domain, its subdomain and mailbox move to the new account; its folder and mail
are copied into the new home and owned by the new user; the old account keeps its
own files and no longer serves the domain; refusals leave nothing behind."""
import os, pwd, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "convert domain test password 1234"


def clean():
    st, existing = api("GET", "/accounts?limit=500")
    for a in existing["items"]:
        if a["username"].startswith("cvt"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"].startswith("cvt"):
            api("DELETE", f"/backups/{o['id']}")


clean()
st, pk = api("GET", "/packages")
pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
st, a = api("POST", "/accounts", {"username": "cvtold", "domain": "cvtold.xcp.test", "package_id": pkg, "password": PW})
wait_job(a["job_id"])
user = Session()
user.login("cvtold", PW)
st, d = api("POST", f"/accounts/{a['id']}/domains", {"kind": "addon", "name": "cvtshop.xcp.test"})
check(st in (200, 201, 202), "the customer adds an addon domain", f"{st} {d}")
wait_job(d["job_id"])
shop = d["id"]
st, s = api("POST", f"/accounts/{a['id']}/domains", {"kind": "sub", "name": "blog", "parent_id": shop})
wait_job(s["job_id"])
st, mail = api("GET", f"/accounts/{a['id']}/mail")
dom = next(x for x in mail["domains"] if x["name"] == "cvtshop.xcp.test")
st, box = api("POST", f"/accounts/{a['id']}/mailboxes", {"domain_id": dom["id"], "local": "info", "password": PW})
wait_job(box["job_id"])

# Content in the old account: the shop's site, another domain's file, a mailbox message.
home = "/home/cvtold"
os.makedirs(f"{home}/domains/cvtshop.xcp.test/blog", exist_ok=True)
for path, body in ((f"{home}/domains/cvtshop.xcp.test/index.html", "shop home"), (f"{home}/domains/cvtshop.xcp.test/blog/post.txt", "a post"), (f"{home}/public_html/old-only.txt", "stays")):
    open(path, "w").write(body)
os.symlink("/etc/passwd", f"{home}/domains/cvtshop.xcp.test/link")
maildir = f"{home}/mail/cvtshop.xcp.test/info/Maildir/cur"
os.makedirs(maildir, exist_ok=True)
open(f"{maildir}/1.msg", "w").write("Subject: kept\n\nhello")
os.system(f"chown -R cvtold:cvtold {home}/domains {home}/mail {home}/public_html")

# Refusals first.
st, ds = api("GET", f"/accounts/{a['id']}/domains")
primary = next(x for x in ds["items"] if x["kind"] == "primary")
st, r = api("POST", f"/domains/{primary['id']}/convert", {"username": "cvtnew", "package_id": pkg, "password": PW})
check(st == 409 and r.get("code") == "not_addon", "the primary domain cannot be converted", f"{st} {r}")
st, r = api("POST", f"/domains/{shop}/convert", {"username": "cvtold", "package_id": pkg, "password": PW})
check(st == 409 and r.get("code") == "username_taken", "a taken username is refused", f"{st} {r}")
st, r = user.call("POST", f"/domains/{shop}/convert", {"username": "cvtnew", "package_id": pkg, "password": PW})
check(st == 403, "a customer cannot convert a domain", f"{st}")
st, chk = api("GET", "/accounts?search=cvtnew")
check(chk["items"] == [], "and nothing was made")

st, r = api("POST", f"/domains/{shop}/convert", {"username": "cvtnew", "package_id": pkg, "password": PW, "email": "new@cvtshop.xcp.test"})
check(st == 202 and r["primary_domain"] == "cvtshop.xcp.test", "the admin converts the domain", f"{st} {r}")
new = r["id"]
wait_job(r["job_id"])
for _ in range(90):
    if os.path.exists("/home/cvtnew/public_html/blog/post.txt") and os.path.exists("/home/cvtnew/mail/cvtshop.xcp.test/info/Maildir/cur/1.msg"):
        break
    time.sleep(1)
uid = pwd.getpwnam("cvtnew").pw_uid
check(open("/home/cvtnew/public_html/index.html").read() == "shop home", "the site's files are in the new home")
check(open("/home/cvtnew/public_html/blog/post.txt").read() == "a post", "with the subfolder")
check(os.stat("/home/cvtnew/public_html/index.html").st_uid == uid and os.stat("/home/cvtnew/mail/cvtshop.xcp.test/info/Maildir/cur/1.msg").st_uid == uid, "owned by the new user")
check(not os.path.lexists("/home/cvtnew/public_html/link"), "a link is not copied")
check(open(f"{home}/domains/cvtshop.xcp.test/index.html").read() == "shop home", "the originals stay in the old account")
check(not os.path.exists("/home/cvtnew/public_html/old-only.txt"), "and the old account's other files did not come along")

st, ds = api("GET", f"/accounts/{new}/domains")
names = {x["name"]: x for x in ds["items"]}
check(names["cvtshop.xcp.test"]["kind"] == "primary" and names["cvtshop.xcp.test"]["docroot"] == "public_html" and "blog.cvtshop.xcp.test" in names, "the new account has the domain as primary with its subdomain", str(list(names)))
st, ds = api("GET", f"/accounts/{a['id']}/domains")
check(all("cvtshop" not in x["name"] for x in ds["items"]), "the old account no longer has them", str([x["name"] for x in ds["items"]]))
st, z = api("GET", "/dns/zones")
check(any(x["name"] == "cvtshop.xcp.test" and x["account_id"] == new for x in z["items"]), "the DNS zone went with it", str(z)[:200])
st, mb = api("GET", f"/accounts/{new}/mail")
check(any(m["local"] == "info" for m in sum([x.get("mailboxes", []) for x in mb.get("domains", [])], [])) or "info" in str(mb), "the mailbox is the new account's", str(mb)[:200])
# Apache serves it from the new home.
vh = open("/etc/apache2/xcp/vhosts/cvtnew.conf").read() if os.path.exists("/etc/apache2/xcp/vhosts/cvtnew.conf") else ""
check("/home/cvtnew/public_html" in vh and "cvtshop.xcp.test" in vh, "Apache serves it from the new account's folder", vh[:200])
old = os.popen("cat /etc/apache2/xcp/vhosts/cvtold.conf").read()
check("cvtshop.xcp.test" not in old, "and the old account's virtual hosts no longer have it")
newlogin = Session()
newlogin.login("cvtnew", PW)
st, me = newlogin.call("GET", "/me")
check(st == 200 and me["account_id"] == new, "the new account's owner can sign in", f"{st} {me}")
clean()
finish()
