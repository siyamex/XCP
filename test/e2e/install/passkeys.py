#!/usr/bin/env python3
"""End-to-end test of passkeys (ADR-0048), run as root on a server where XCP
is installed, with a software authenticator in pure Python (P-256 ECDSA, a
little CBOR): a login adds a passkey after confirming its password, signs in
with it alone and as the second factor after its password; a panel reached
by IP address refuses passkeys; a wrong signature, another site's origin and
a removed passkey are refused."""
import base64, hashlib, json, os, secrets, struct, urllib.request

from xcpe2e import API, _ctx, admin, check, finish
import http.cookiejar, urllib.error

PW = "passkey test password 1234"
HOST = "localhost:2443"
ORIGIN = "https://" + HOST
RP_ID = "localhost"

# --- P-256 -----------------------------------------------------------------
P = 2**256 - 2**224 + 2**192 + 2**96 - 1
N = 0xFFFFFFFF00000000FFFFFFFFFFFFFFFFBCE6FAADA7179E84F3B9CAC2FC632551
A = P - 3
G = (0x6B17D1F2E12C4247F8BCE6E563A440F277037D812DEB33A0F4A13945D898C296, 0x4FE342E2FE1A7F9B8EE7EB4A7C0F9E162BCE33576B315ECECBB6406837BF51F5)


def add(p1, p2):
    if p1 is None:
        return p2
    if p2 is None:
        return p1
    if p1[0] == p2[0] and (p1[1] + p2[1]) % P == 0:
        return None
    if p1 == p2:
        lam = (3 * p1[0] * p1[0] + A) * pow(2 * p1[1], P - 2, P) % P
    else:
        lam = (p2[1] - p1[1]) * pow(p2[0] - p1[0], P - 2, P) % P
    x = (lam * lam - p1[0] - p2[0]) % P
    return x, (lam * (p1[0] - x) - p1[1]) % P


def mul(k, pt):
    out = None
    while k:
        if k & 1:
            out = add(out, pt)
        pt, k = add(pt, pt), k >> 1
    return out


def der_int(v):
    b = v.to_bytes(32, "big").lstrip(b"\x00") or b"\x00"
    if b[0] & 0x80:
        b = b"\x00" + b
    return b"\x02" + bytes([len(b)]) + b


def sign(d, msg):
    z = int.from_bytes(hashlib.sha256(msg).digest(), "big")
    while True:
        k = secrets.randbelow(N - 1) + 1
        r = mul(k, G)[0] % N
        s = pow(k, N - 2, N) * (z + r * d) % N
        if r and s:
            body = der_int(r) + der_int(s)
            return b"\x30" + bytes([len(body)]) + body


# --- CBOR (what attestation needs) -----------------------------------------
def cbor(v):
    def head(major, n):
        if n < 24:
            return bytes([major << 5 | n])
        if n < 256:
            return bytes([major << 5 | 24, n])
        return bytes([major << 5 | 25]) + struct.pack(">H", n)
    if isinstance(v, bool):
        raise TypeError
    if isinstance(v, int):
        return head(0, v) if v >= 0 else head(1, -1 - v)
    if isinstance(v, bytes):
        return head(2, len(v)) + v
    if isinstance(v, str):
        return head(3, len(v.encode())) + v.encode()
    if isinstance(v, dict):
        return head(5, len(v)) + b"".join(cbor(k) + cbor(x) for k, x in v.items())
    raise TypeError(type(v))


def b64u(b):
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def unb64u(s):
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


class Authenticator:
    def __init__(self):
        self.d = secrets.randbelow(N - 1) + 1
        self.pub = mul(self.d, G)
        self.id = os.urandom(32)
        self.user = b""
        self.count = 0

    def auth_data(self, attested):
        self.count += 1
        flags = 0x01 | 0x04 | (0x40 if attested else 0)
        out = hashlib.sha256(RP_ID.encode()).digest() + bytes([flags]) + struct.pack(">I", self.count)
        if attested:
            key = cbor({1: 2, 3: -7, -1: 1, -2: self.pub[0].to_bytes(32, "big"), -3: self.pub[1].to_bytes(32, "big")})
            out += b"\x00" * 16 + struct.pack(">H", len(self.id)) + self.id + key
        return out

    def client_data(self, typ, opts, origin=ORIGIN):
        pk = opts["publicKey"]
        if pk.get("user", {}).get("id"):
            self.user = unb64u(pk["user"]["id"])
        return json.dumps({"type": typ, "challenge": pk["challenge"], "origin": origin, "crossOrigin": False}).encode()

    def create(self, opts):
        cd = self.client_data("webauthn.create", opts)
        att = cbor({"fmt": "none", "attStmt": {}, "authData": self.auth_data(True)})
        return {"id": b64u(self.id), "rawId": b64u(self.id), "type": "public-key", "clientExtensionResults": {},
                "response": {"clientDataJSON": b64u(cd), "attestationObject": b64u(att)}}

    def get(self, opts, origin=ORIGIN, break_sig=False):
        cd = self.client_data("webauthn.get", opts, origin)
        ad = self.auth_data(False)
        sig = sign(self.d, ad + hashlib.sha256(cd).digest())
        if break_sig:
            sig = sign(self.d, b"something else")
        return {"id": b64u(self.id), "rawId": b64u(self.id), "type": "public-key", "clientExtensionResults": {},
                "response": {"clientDataJSON": b64u(cd), "authenticatorData": b64u(ad), "signature": b64u(sig), "userHandle": b64u(self.user)}}


class Browser:
    """A session that reaches the panel as https://localhost:2443 (passkeys need a name)."""

    def __init__(self, host=HOST):
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPSHandler(context=_ctx), urllib.request.HTTPCookieProcessor(self.jar))
        self.host, self.csrf = host, ""

    def call(self, method, path, body=None):
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(API + path, data=data, method=method)
        req.add_header("Host", self.host)
        req.add_header("Origin", "https://" + self.host)
        if data is not None:
            req.add_header("Content-Type", "application/json")
        if method != "GET" and self.csrf:
            req.add_header("X-CSRF-Token", self.csrf)
        try:
            with self.opener.open(req) as r:
                raw = r.read()
                return r.status, (json.loads(raw) if raw else None)
        except urllib.error.HTTPError as e:
            return e.code, json.loads(e.read() or b"null")

    def login(self, user, password):
        st, r = self.call("POST", "/auth/login", {"username": user, "password": password})
        self.csrf = (r or {}).get("csrf_token", "")
        return st, r


admin_session = admin()
api = admin_session.call
st, ls = api("GET", "/accounts")
for a in ls["items"]:
    if a["username"] == "pkc1":
        st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "pkc1"})
        admin_session.wait_job(t["job_id"])
st, pk = api("GET", "/packages")
st, a = api("POST", "/accounts", {"username": "pkc1", "domain": "pkc1.xcp.test", "package_id": next(p for p in pk["items"] if p["name"] == "Default")["id"], "password": PW})
admin_session.wait_job(a["job_id"])

# By IP address: no passkeys.
ip = Browser("127.0.0.1:2443")
st, e = ip.call("POST", "/auth/passkey/begin")
check(st == 409 and e.get("code") == "passkey_host", "a panel reached by IP address refuses passkeys", f"{st} {e}")

b = Browser()
st, r = b.login("pkc1", PW)
check(st == 200 and not r["mfa_required"], "the customer signs in with its password", f"{st} {r}")
key = Authenticator()
st, opts = b.call("POST", "/me/passkeys/begin", {"name": "e2e key"})
check(st == 200 and opts["publicKey"]["rp"]["id"] == RP_ID and opts["publicKey"]["authenticatorSelection"]["userVerification"] == "required",
      "adding a passkey starts, user verification required", f"{st} {opts}")
st, r = b.call("POST", "/me/passkeys/finish", {"ceremony": opts["ceremony"], "credential": key.create(opts)})
check(st == 201 and r["passkey"]["host"] == RP_ID and len(r["recovery_codes"] or []) == 10, "the passkey is stored, with recovery codes", f"{st} {r}")
recovery = (r or {}).get("recovery_codes") or [""]
st, me = b.call("GET", "/me")
check(me["passkeys"] is True, "the login says it has passkeys")

# Passwordless.
c = Browser()
st, opts = c.call("POST", "/auth/passkey/begin")
st, r = c.call("POST", "/auth/passkey/finish", {"ceremony": opts["ceremony"], "credential": key.get(opts)})
c.csrf = (r or {}).get("csrf_token", "")
st2, me = c.call("GET", "/me")
check(st == 200 and st2 == 200 and me["username"] == "pkc1", "the passkey alone signs in", f"{st} {r} {st2}")

# Second factor.
d = Browser()
st, r = d.login("pkc1", PW)
check(r["mfa_required"] and "passkey" in r["mfa_methods"], "the password now needs a second factor", str(r))
st, me = d.call("GET", "/me")
check(st == 401, "not signed in before it", f"{st}")
st, opts = d.call("POST", "/auth/2fa/passkey/begin")
st, _ = d.call("POST", "/auth/2fa/passkey/finish", {"ceremony": opts["ceremony"], "credential": key.get(opts)})
st2, me = d.call("GET", "/me")
check(st == 204 and st2 == 200, "the passkey completes it", f"{st} {st2}")
e2 = Browser()
e2.login("pkc1", PW)
st, _ = e2.call("POST", "/auth/2fa/verify", {"code": recovery[0]})
check(st == 204, "a recovery code completes it too", f"{st}")

# Refusals.
for what, kw in (("a wrong signature", {"break_sig": True}), ("another site's origin", {"origin": "https://evil.example"})):
    x = Browser()
    st, opts = x.call("POST", "/auth/passkey/begin")
    st, e = x.call("POST", "/auth/passkey/finish", {"ceremony": opts["ceremony"], "credential": key.get(opts, **kw)})
    check(st == 401 and e.get("code") == "passkey_failed", f"{what} is refused", f"{st} {e}")

# Removing needs a recent password; then the passkey is useless.
st, lst = b.call("GET", "/me/passkeys")
pid = lst["items"][0]["id"]
st, _ = c.call("DELETE", f"/me/passkeys/{pid}")
check(st == 204, "the passkey is removed", f"{st}")
x = Browser()
st, opts = x.call("POST", "/auth/passkey/begin")
st, e = x.call("POST", "/auth/passkey/finish", {"ceremony": opts["ceremony"], "credential": key.get(opts)})
check(st == 401, "a removed passkey cannot sign in", f"{st} {e}")
st, r = Browser().login("pkc1", PW)
check(not r["mfa_required"], "without passkeys the password alone signs in again", str(r))

st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": "pkc1"})
admin_session.wait_job(t["job_id"])
finish()
