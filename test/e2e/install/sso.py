#!/usr/bin/env python3
"""End-to-end test of single sign-on for admins (ADM-SEC-13, ADR-0109), run as root on a server where XCP is
installed. A small OpenID Connect provider runs on 127.0.0.1 (http is allowed for this machine) and signs
ID tokens with an RSA key made by openssl. The browser is played by this script: start the sign-in, let
the provider issue a code, come back to the callback. A staff login with the token's email address gets a
session, with no password and no second factor; a wrong state, an unknown address, an unverified address,
a forged signature and a provider that is off are refused with a word on the login page's address;
customers cannot read the settings; the client secret never comes back."""
import base64, hashlib, http.client, http.server, json, os, ssl, subprocess, tempfile, threading, time, urllib.parse

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api = admin_session.call
PW = "sso test password 1234"
CLIENT, SECRET = "xcp-e2e", "e2e-client-secret-XYZ"
REDIRECT = "https://panel.example.com:2443/api/v1/auth/oidc/callback"
EMAIL = "sso-e2e@example.test"
KEYDIR = tempfile.mkdtemp(prefix="sso-e2e-", dir="/var/log")
KEY = os.path.join(KEYDIR, "key.pem")
subprocess.run(["openssl", "genrsa", "-out", KEY, "2048"], capture_output=True, check=True)


def b64(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


mod = subprocess.run(["openssl", "rsa", "-in", KEY, "-noout", "-modulus"], capture_output=True, text=True).stdout.strip().split("=")[1]
N = b64(bytes.fromhex(mod))


def sign(data: bytes) -> bytes:
    return subprocess.run(["openssl", "dgst", "-sha256", "-sign", KEY], input=data, capture_output=True, check=True).stdout


class Provider(http.server.BaseHTTPRequestHandler):
    codes = {}       # code -> (challenge, nonce)
    claims = {}      # what the next token says, over the defaults
    forge = False    # sign with a key the provider does not publish

    def log_message(self, *a):
        pass

    def reply(self, obj, status=200):
        b = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        base = f"http://127.0.0.1:{self.server.server_port}"
        if self.path == "/.well-known/openid-configuration":
            self.reply({"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token", "jwks_uri": base + "/jwks"})
        elif self.path == "/jwks":
            self.reply({"keys": [{"kty": "RSA", "kid": "e2e", "use": "sig", "alg": "RS256", "n": N, "e": "AQAB"}]})
        else:
            self.send_response(404)
            self.end_headers()

    def do_POST(self):
        base = f"http://127.0.0.1:{self.server.server_port}"
        form = urllib.parse.parse_qs(self.rfile.read(int(self.headers.get("Content-Length", 0))).decode())
        f = lambda k: (form.get(k) or [""])[0]
        info = Provider.codes.pop(f("code"), None)
        ok = info and f("client_id") == CLIENT and f("client_secret") == SECRET and f("redirect_uri") == REDIRECT and \
            b64(hashlib.sha256(f("code_verifier").encode()).digest()) == info[0]
        if not ok:
            return self.reply({"error": "invalid_grant"}, 400)
        c = {"iss": base, "sub": "e2e-user", "aud": CLIENT, "exp": int(time.time()) + 3600, "iat": int(time.time()), "nonce": info[1],
             "email": EMAIL, "email_verified": True}
        c.update(Provider.claims)
        head = b64(json.dumps({"alg": "RS256", "typ": "JWT", "kid": "e2e"}).encode())
        body = b64(json.dumps(c).encode())
        sig = sign((head + "." + body).encode())
        if Provider.forge:
            sig = bytes(len(sig))
        self.reply({"id_token": f"{head}.{body}.{b64(sig)}", "token_type": "Bearer"})


srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Provider)
PORT = srv.server_address[1]
threading.Thread(target=srv.serve_forever, daemon=True).start()
ISSUER = f"http://127.0.0.1:{PORT}"

ctx = ssl.create_default_context(cafile="/etc/xcp/ssl/panel.crt")


def panel(method, path, cookies=""):
    """One request to the panel without following a redirect: status, the Location and the cookies set."""
    c = http.client.HTTPSConnection("127.0.0.1", 2443, context=ctx, timeout=15)
    c.request(method, path, headers={"Cookie": cookies, "Host": "127.0.0.1:2443"})
    r = c.getresponse()
    r.read()
    jar = "; ".join(x.split(";")[0] for x in r.msg.get_all("Set-Cookie") or [])
    out = (r.status, r.getheader("Location", ""), jar)
    c.close()
    return out


def browser_signin(claims=None, forge=False, state_override=None):
    """The whole round trip. Returns (location after the callback, the cookies it set)."""
    Provider.claims, Provider.forge = claims or {}, forge
    st, loc, jar = panel("GET", "/api/v1/auth/oidc/start")
    if st != 302 or not loc.startswith(ISSUER):
        return loc, jar
    q = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
    code = "code-" + q["state"][0][:10]
    Provider.codes[code] = (q["code_challenge"][0], q["nonce"][0])
    state = state_override or q["state"][0]
    st, loc, jar2 = panel("GET", f"/api/v1/auth/oidc/callback?code={code}&state={urllib.parse.quote(state)}", jar)
    return loc, jar2


def offered(host="panel.example.com:2443"):
    """What the login page is told, asked under the address the provider sends the browser back to."""
    c = http.client.HTTPSConnection("127.0.0.1", 2443, context=ctx, timeout=15)
    c.request("GET", "/api/v1/auth/oidc", headers={"Host": host})
    r = c.getresponse()
    body = json.loads(r.read() or b"null")
    c.close()
    return r.status, body


def me(cookies):
    c = http.client.HTTPSConnection("127.0.0.1", 2443, context=ctx, timeout=15)
    c.request("GET", "/api/v1/me", headers={"Cookie": cookies})
    r = c.getresponse()
    body = json.loads(r.read() or b"null")
    c.close()
    return r.status, body


def clean():
    st, l = api("GET", "/staff")
    for m in l.get("items", []) if st == 200 else []:
        if m["username"] == "ssoe2e":
            api("DELETE", f"/staff/{m['id']}")
    api("PUT", "/server/sso", {"enabled": False, "issuer": ISSUER, "client_id": CLIENT, "redirect_uri": REDIRECT})


try:
    clean()
    st, m = api("POST", "/staff", {"username": "ssoe2e", "password": PW, "email": EMAIL, "areas": ["dns"]})
    check(st == 201, "a staff login with an email address", f"{st} {m}")

    st, p = api("GET", "/server/sso")
    check(st == 200 and "client_secret" not in p, "the settings are readable", f"{st} {p}")
    for body, what in (({"enabled": True, "issuer": "http://idp.example.com", "client_id": CLIENT, "client_secret": SECRET, "redirect_uri": REDIRECT}, "a plain http provider off this machine"),
                       ({"enabled": True, "issuer": ISSUER, "client_id": CLIENT, "client_secret": SECRET, "redirect_uri": "https://panel.example.com/login"}, "a wrong redirect address"),
                       ):
        st, r = api("PUT", "/server/sso", body)
        check(st == 400, f"{what} is refused", f"{st} {r}")
    if not p["secret_set"]:  # a secret saved by an earlier run stays: then switching on without one is allowed
        st, r = api("PUT", "/server/sso", {"enabled": True, "issuer": ISSUER, "client_id": CLIENT, "redirect_uri": REDIRECT})
        check(st == 400, "switching on without a secret is refused", f"{st} {r}")
    api("PUT", "/server/sso", {"enabled": False, "issuer": ISSUER, "client_id": CLIENT, "redirect_uri": REDIRECT})
    st, t = api("POST", "/server/sso/test", {"issuer": ISSUER})
    check(st == 200 and t["ok"] and t["keys"] == 1 and t["token_endpoint"].endswith("/token"), "the provider is looked at: its document and its key", f"{st} {t}")
    st, t = api("POST", "/server/sso/test", {"issuer": "http://127.0.0.1:1"})
    check(st == 200 and not t["ok"] and t["detail"], "a provider that is not there says so", f"{st} {t}")

    st, r = offered()
    check(st == 200 and r["enabled"] is False, "nothing is offered before it is set up", f"{st} {r}")
    loc, jar = browser_signin()
    check(loc == "/login?sso_error=not_enabled", "starting while it is off goes back to the login page", loc)

    st, r = api("PUT", "/server/sso", {"enabled": True, "issuer": ISSUER, "client_id": CLIENT, "client_secret": SECRET, "label": "E2E IdP", "redirect_uri": REDIRECT, "allowed_domains": ["example.test"]})
    check(st == 200 and r["enabled"] and r["secret_set"] and SECRET not in str(r), "single sign-on is set up, and the secret does not come back", f"{st} {r}")
    st, r = offered()
    check(st == 200 and r["enabled"] and r["label"] == "E2E IdP", "the login page is told to offer it", f"{st} {r}")
    st, r = offered("127.0.0.1:2443")
    check(st == 200 and r["enabled"] is False, "but not under another address, where it could not finish", f"{st} {r}")

    # The good sign-in.
    loc, jar = browser_signin()
    check(loc == "/" and "session" in jar, "a sign-in lands on the panel with a session cookie", f"{loc} {jar[:60]}")
    st, who = me(jar)
    check(st == 200 and who["username"] == "ssoe2e" and who["role"] == "admin", "as the staff login with that address", f"{st} {str(who)[:200]}")
    st, who2 = me(jar)
    check(st == 200, "and the session lasts")

    # Refusals: each goes back to the login page with a word and sets no session.
    for what, kw, want in (
        ("a wrong state", {"state_override": "not-the-state"}, "bad_state"),
        ("an address no admin has", {"claims": {"email": "nobody@example.test"}}, "no_account"),
        ("an address of another domain", {"claims": {"email": "x@other.example"}}, "domain_not_allowed"),
        ("an unverified address", {"claims": {"email_verified": False}}, "email_unverified"),
        ("a token for another client", {"claims": {"aud": "someone-else"}}, "bad_token"),
        ("an expired token", {"claims": {"exp": int(time.time()) - 3600}}, "bad_token"),
        ("a forged signature", {"forge": True}, "bad_token"),
    ):
        loc, jar = browser_signin(**kw)
        check(loc == f"/login?sso_error={want}" and "session" not in jar, f"{what} is refused ({want})", f"{loc} {jar[:50]}")
    st, a = api("GET", "/audit?action=auth.sso&limit=50")
    check(st == 200 and len(a["items"]) >= 7, "the refusals are in the audit log", f"{st} {str(a)[:150]}")
    st, a = api("GET", "/audit?action=auth.login&limit=50")
    check(st == 200 and any("sso" in str(x.get("details")) for x in a["items"]), "and the sign-in, marked as single sign-on")

    # A reused code or a callback with no sign-in.
    st, loc, jar = panel("GET", "/api/v1/auth/oidc/callback?code=abc&state=def")
    check(st == 302 and loc == "/login?sso_error=bad_state", "a callback that was not started here is refused", f"{st} {loc}")

    # Customers cannot read or change the settings.
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, ex = api("GET", "/accounts?limit=500")
    for a in ex["items"]:
        if a["username"] == "sso1":
            st, t2 = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "sso1"})
            admin_session.wait_job(t2["job_id"])
    st, acc = api("POST", "/accounts", {"username": "sso1", "domain": "sso1.xcp.test", "package_id": pkg, "password": PW, "email": EMAIL})
    admin_session.wait_job(acc["job_id"])
    cust = Session()
    cust.login("sso1", PW)
    for method, path, body in (("GET", "/server/sso", None), ("PUT", "/server/sso", {"enabled": False}), ("POST", "/server/sso/test", {})):
        st, r = cust.call(method, path, body)
        check(st == 403, f"a customer cannot {method} {path}", f"{st}")
    loc, jar = browser_signin(claims={"email": EMAIL})
    check(loc == "/" , "a customer with the same address does not matter: the admin's login is the one", loc)
    st, who = me(jar)
    check(who["role"] == "admin", "and the session is the admin's", str(who)[:100])
    api("POST", f"/accounts/{acc['id']}/terminate", {"confirm": "sso1"})

    # Off again.
    st, r = api("PUT", "/server/sso", {"enabled": False, "issuer": ISSUER, "client_id": CLIENT, "redirect_uri": REDIRECT})
    check(st == 200 and r["enabled"] is False and r["secret_set"], "switched off, the secret is kept", f"{st} {r}")
    loc, jar = browser_signin()
    check(loc == "/login?sso_error=not_enabled", "and no sign-in starts")
finally:
    clean()
    srv.shutdown()
    subprocess.run(["rm", "-rf", KEYDIR])
finish()
