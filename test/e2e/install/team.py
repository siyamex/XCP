#!/usr/bin/env python3
"""End-to-end test of sub-users (USR-DASH-07, ADR-0069), run as root on a
server where XCP is installed: an account's owner adds a sub-user for the
areas of the panel they choose; the sub-user can use those and nothing
else, with a session and with an API token; another account's data is not
theirs; a change of areas applies at once; switching off, deleting and a
suspended account shut them out; a backup restores them."""
import base64, json, os, socket, time, urllib.error, urllib.request

from xcpe2e import API, Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "team test password 1234"
PW2 = "a second long password 5678"


def bearer(path, token, method="GET", body=None):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(API + path, data=data, method=method, headers={"Authorization": "Bearer " + token, "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, context=_ctx) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


def cookie_header(sess):
    for h in sess.opener.handlers:
        if isinstance(h, urllib.request.HTTPCookieProcessor):
            return "; ".join(f"{c.name}={c.value}" for c in h.cookiejar)
    return ""


def open_terminal(sess, account_id):
    """Opens the account's terminal over a WebSocket; returns the socket, or None when refused."""
    raw = socket.create_connection(("127.0.0.1", 2443), timeout=15)
    sock = _ctx.wrap_socket(raw, server_hostname="127.0.0.1")
    key = base64.b64encode(os.urandom(16)).decode()
    crlf = chr(13) + chr(10)
    lines = [f"GET /api/v1/accounts/{account_id}/terminal?cols=80&rows=24 HTTP/1.1", "Host: 127.0.0.1:2443", "Upgrade: websocket", "Connection: Upgrade",
             f"Sec-WebSocket-Key: {key}", "Sec-WebSocket-Version: 13", "Origin: https://127.0.0.1:2443", f"Cookie: {cookie_header(sess)}"]
    sock.sendall((crlf.join(lines) + crlf + crlf).encode())
    head = b""
    end = (crlf + crlf).encode()
    while end not in head:
        b = sock.recv(1)
        if not b:
            break
        head += b
    if not head or int(head.split(b" ", 2)[1]) != 101:
        sock.close()
        return None
    return sock


def closes_within(sock, seconds):
    """True when the server ends the connection (a close frame or EOF) within the time; shell output is ignored."""
    end = time.time() + seconds
    sock.settimeout(5)
    while time.time() < end:
        try:
            data = sock.recv(65536)
        except socket.timeout:
            continue
        except OSError:
            return True
        if not data:
            return True
        # A close frame starts with 0x88; shell output arrives as binary or text frames.
        if data[0] & 0x0F == 8:
            return True
    return False


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("tm1", "tm2"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, orph = api("GET", "/server/backups")
    for o in orph.get("items", []):
        if o["username"] in ("tm1", "tm2"):
            api("DELETE", f"/backups/{o['id']}")
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] == "Team e2e":
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "Team e2e":
            api("DELETE", f"/feature-lists/{f['id']}")


clean()
st, pk = api("GET", "/packages")
base = next(p for p in pk["items"] if p["name"] == "Default")
st, fls = api("GET", "/feature-lists")
features = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
# A package with the ssh feature and a jailed shell, so that the account has a terminal to open.
st, fl = api("POST", "/feature-lists", {"name": "Team e2e", "features": sorted(set(features) | {"ssh"})})
st, p = api("POST", "/packages", {"name": "Team e2e", "feature_list_id": fl["id"], "limits": dict(base["limits"], shell="jailed")})
pkg = p["id"]
ids, owners = {}, {}
for name in ("tm1", "tm2"):
    st, a = api("POST", "/accounts", {"username": name, "domain": f"{name}.xcp.test", "package_id": pkg, "password": PW})
    wait_job(a["job_id"])
    ids[name] = a["id"]
    owners[name] = Session()
    owners[name].login(name, PW)
A1, A2 = ids["tm1"], ids["tm2"]
o1, o2 = owners["tm1"], owners["tm2"]
boxes = {}
for name, o in owners.items():
    st, m = o.call("GET", f"/accounts/{ids[name]}/mail")
    st, r = o.call("POST", f"/accounts/{ids[name]}/mailboxes", {"domain_id": m["domains"][0]["id"], "local": "info", "password": PW})
    o.wait_job(r["job_id"])
    boxes[name] = r["id"]

# The owner's team.
st, t = o1.call("GET", f"/accounts/{A1}/team")
check(st == 200 and t["items"] == [] and t["max"] == 20 and {"email", "files"} <= {a["name"] for a in t["areas"]}
      and any(a["name"] == "files" and a["full"] for a in t["areas"]) and any(a["name"] == "email" and not a["full"] for a in t["areas"]),
      "the owner sees an empty team and the areas, with those that reach everything marked", str(t)[:300])
for what, body in {"no areas": {"name": "ann", "password": PW, "permissions": []}, "an unknown area": {"name": "ann", "password": PW, "permissions": ["root"]},
                   "a weak password": {"name": "ann", "password": "short", "permissions": ["email"]}, "a bad name": {"name": "Ann Smith", "password": PW, "permissions": ["email"]}}.items():
    st, r = o1.call("POST", f"/accounts/{A1}/team", body)
    check(st == 400, f"{what} is refused", f"{st} {r}")
st, r = o2.call("GET", f"/accounts/{A1}/team")
check(st == 404, "another account's owner cannot see this team", f"{st}")
st, ann = o1.call("POST", f"/accounts/{A1}/team", {"name": "ann", "password": PW2, "permissions": ["email", "dns"], "email": "ann@tm1.xcp.test"})
check(st == 201 and ann["username"] == "tm1.ann" and ann["must_change_password"] and ann["permissions"] == ["email", "dns"], "the owner adds a sub-user", f"{st} {ann}")
st, r = o1.call("POST", f"/accounts/{A1}/team", {"name": "ann", "password": PW2, "permissions": ["email"]})
check(st == 400, "the same name twice is refused", f"{st}")
st, acc = api("POST", "/accounts", {"username": "tm1x", "domain": "tm1x.xcp.test", "package_id": pkg, "password": PW})
if st in (200, 201, 202):
    wait_job(acc["job_id"])
    api("POST", f"/accounts/{acc['id']}/terminate", {"confirm": "tm1x"})

# The sub-user.
ann_s = Session()
check(ann_s.login("tm1.ann", PW2) == 200, "it signs in with the name tm1.ann")
st, me = ann_s.call("GET", "/me")
check(st == 200 and me["sub_user"] and me["permissions"] == ["email", "dns"] and me["role"] == "user" and me["account_id"] == A1, "it is shown as a customer of the account with its areas", str(me))
st, r = ann_s.call("GET", f"/accounts/{A1}/mail")
check(st != 200, "it must change its password before anything else", f"{st}")
st, r = ann_s.call("POST", "/me/password", {"current_password": PW2, "new_password": PW})
check(st == 204, "it changes its password", f"{st} {r}")

def shut(call, what):
    st, r = call
    check(st == 403, what, f"{st} {str(r)[:120]}")

st, r = ann_s.call("GET", f"/accounts/{A1}/mail")
check(st == 200, "it uses the area it was given: mail", f"{st}")
st, r = ann_s.call("GET", "/dns/zones")
check(st == 200, "and another: DNS", f"{st}")
shut(ann_s.call("GET", f"/accounts/{A1}/files?path="), "files are shut to it")
shut(ann_s.call("GET", f"/accounts/{A1}/databases"), "so are databases")
shut(ann_s.call("GET", f"/accounts/{A1}/cron"), "so is cron")
shut(ann_s.call("GET", f"/accounts/{A1}/team"), "it cannot read the team")
shut(ann_s.call("POST", f"/accounts/{A1}/team", {"name": "eve", "password": PW, "permissions": ["files"]}), "or add to it")
shut(ann_s.call("PUT", f"/team/{ann['id']}", {"permissions": ["files", "ssh"]}), "or give itself more")
shut(ann_s.call("GET", "/search?q=tm1"), "or search the whole account")
shut(ann_s.call("GET", "/server/status"), "or reach the server's pages")
st, r = ann_s.call("GET", f"/accounts/{A2}/mail")
check(st in (403, 404), "another account's mail is not its either", f"{st}")
st, r = ann_s.call("PUT", f"/mailboxes/{boxes['tm2']}/password", {"password": PW2})
check(st in (403, 404), "nor another account's mailbox", f"{st}")
st, r = ann_s.call("PUT", f"/mailboxes/{boxes['tm1']}/password", {"password": PW2})
check(st in (200, 202), "its own account's mailbox it can change", f"{st} {r}")
if st in (200, 202) and "job_id" in (r or {}):
    j = ann_s.wait_job(r["job_id"])  # a sub-user sees the jobs it started: this one must be found and finish
    check(j.get("status") == "succeeded", "the job it started is shown to it and succeeds", str(j)[:200])
st, owner_jobs = o1.call("POST", f"/accounts/{A1}/mailboxes", {"domain_id": o1.call("GET", f"/accounts/{A1}/mail")[1]["domains"][0]["id"], "local": "sales", "password": PW})
if st in (200, 201, 202):
    st, j = ann_s.call("GET", f"/jobs/{owner_jobs['job_id']}")
    check(st == 404, "a job the owner started is not shown to it", f"{st}")

# An API token is limited the same way.
st, tok = ann_s.call("POST", "/me/tokens", {"name": "e2e", "scope": "read", "password": PW})
check(st == 201 and tok.get("secret"), "it makes an API token", f"{st}")
if st == 201:
    secret = tok["secret"]
    check(bearer(f"/accounts/{A1}/mail", secret) == 200, "the token reads the mail area")
    check(bearer(f"/accounts/{A1}/files?path=", secret) == 403, "but not files")
    check(bearer(f"/accounts/{A1}/team", secret) == 403, "nor the team")
    check(bearer("/search?q=tm1", secret) == 403, "nor the search")
    check(bearer("/server/status", secret) == 403, "nor the server")

# An open terminal is checked again: take the area away and it closes.
st, m = o1.call("PUT", f"/team/{ann['id']}", {"permissions": ["ssh", "files"]})
sock = open_terminal(ann_s, A1)
check(sock is not None, "with the ssh area it opens a terminal")
if sock:
    time.sleep(1)
    st, m = o1.call("PUT", f"/team/{ann['id']}", {"permissions": ["files"]})
    check(closes_within(sock, 100), "taking the ssh area away closes the terminal that is open", "still open after 100 seconds")
    sock.close()
st, m = o1.call("PUT", f"/team/{ann['id']}", {"permissions": ["files", "stats"]})
sock = open_terminal(ann_s, A1)
check(sock is None, "and without it a terminal does not open")
if sock:
    sock.close()

# A change of areas applies to the next request, session and token alike.
st, m = o1.call("PUT", f"/team/{ann['id']}", {"permissions": ["stats", "files"]})
check(st == 200 and m["permissions"] == ["stats", "files"], "the owner gives it other areas", f"{st} {m}")
st, r = ann_s.call("GET", f"/accounts/{A1}/mail")
check(st == 403, "mail is shut to the same session at once", f"{st}")
st, r = ann_s.call("GET", f"/accounts/{A1}/files?path=")
check(st == 200, "and files are open", f"{st}")
if st == 200:
    check(bearer(f"/accounts/{A1}/files?path=", secret) == 200 and bearer(f"/accounts/{A1}/mail", secret) == 403, "the same for its token")

# Switched off.
st, m = o1.call("PUT", f"/team/{ann['id']}", {"active": False})
check(st == 200 and not m["active"], "the owner switches it off", f"{st}")
st, r = ann_s.call("GET", f"/accounts/{A1}/files?path=")
check(st == 401, "its session ends", f"{st}")
check(bearer(f"/accounts/{A1}/files?path=", secret) == 401, "and its token stops")
check(Session().login("tm1.ann", PW) != 200, "it cannot sign in")
st, m = o1.call("PUT", f"/team/{ann['id']}", {"active": True, "password": PW2})
ann_s = Session()
check(st == 200 and ann_s.login("tm1.ann", PW2) == 200, "switched on with a new password, it signs in", f"{st}")
st, r = ann_s.call("POST", "/me/password", {"current_password": PW2, "new_password": PW})
check(st == 204, "and changes it again", f"{st}")

# Another owner cannot touch it; a suspended account shuts it out.
st, r = o2.call("PUT", f"/team/{ann['id']}", {"active": False})
check(st == 404, "another account's owner cannot change it", f"{st}")
st, t = api("POST", f"/accounts/{A1}/suspend", {"reason": "e2e"})
wait_job(t["job_id"])
st, r = ann_s.call("GET", f"/accounts/{A1}/files?path=")
check(st == 401, "while the account is suspended it is shut out", f"{st}")
st, t = api("POST", f"/accounts/{A1}/unsuspend")
wait_job(t["job_id"])
o1 = Session()  # suspending the account ended the owner's own sessions too
o1.login("tm1", PW)
st, r = ann_s.call("GET", f"/accounts/{A1}/files?path=")
check(st == 200, "and back when it is not", f"{st}")

# A backup brings the team back with the account.
st, b = o1.call("POST", f"/accounts/{A1}/backups")
check(st == 202, "a backup is made", f"{st}")
wait_job(b["job_id"])
st, t = api("POST", f"/accounts/{A1}/terminate", {"confirm": "tm1"})
wait_job(t["job_id"])
check(Session().login("tm1.ann", PW) != 200, "terminating the account removes its sub-users")
st, orph = api("GET", "/server/backups")
mine = [x for x in orph.get("items", []) if x["username"] == "tm1"]
st, rs = api("POST", f"/server/backups/{mine[0]['id']}/restore", {}) if mine else (0, None)
check(st == 202, "the account is restored from its backup", f"{st} {rs}")
if st == 202:
    wait_job(rs["job_id"])
    back = Session()
    check(back.login("tm1.ann", PW) == 200, "the sub-user is back, with the password it had")
    st, me = back.call("GET", "/me")
    check(st == 200 and me["sub_user"] and me["permissions"] == ["stats", "files"], "with its areas", str(me))
    st, a = api("GET", "/accounts")
    A1 = next(x["id"] for x in a["items"] if x["username"] == "tm1")
    o1 = Session()
    o1.login("tm1", PW)
    st, t = o1.call("GET", f"/accounts/{A1}/team")
    ann = t["items"][0] if t["items"] else ann

# Deleted.
st, r = o1.call("DELETE", f"/team/{ann['id']}")
check(st == 204, "the owner deletes it", f"{st}")
check(Session().login("tm1.ann", PW) != 200, "it cannot sign in")
st, t = o1.call("GET", f"/accounts/{A1}/team")
check(st == 200 and t["items"] == [], "the team is empty again", str(t)[:120])
st, r = o1.call("DELETE", f"/team/{boxes['tm1']}")
check(st == 404, "something that is not a sub-user is not reached through the team", f"{st}")

clean()
finish()
