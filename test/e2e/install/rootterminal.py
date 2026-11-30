#!/usr/bin/env python3
"""End-to-end test of the root terminal (ADM-SRV-10), run as root on a server
where XCP is installed: an admin without two-factor sign-in cannot open it;
one with it confirms the password and an authenticator code, gets one
terminal running root's shell, and needs a new confirmation for the next;
wrong codes and customers are refused; opening and closing are audited."""
import base64, hashlib, hmac, json, os, socket, struct, subprocess, time, urllib.request

from xcpe2e import Session, _ctx, admin, check, finish

admin_session = admin()
api = admin_session.call
PW = "root terminal test password 123"
USER = f"rootterm{int(time.time()) % 100000}"
ORIGIN = "https://127.0.0.1:2443"


def totp(secret, at=None):
    key = base64.b32decode(secret.upper() + "=" * (-len(secret) % 8))
    step = int((at or time.time()) // 30)
    mac = hmac.new(key, struct.pack(">Q", step), hashlib.sha1).digest()
    o = mac[-1] & 0x0F
    return f"{(struct.unpack('>I', mac[o:o + 4])[0] & 0x7FFFFFFF) % 1000000:06d}"


def next_step():
    time.sleep(30 - time.time() % 30 + 1)


def cookies(sess):
    for h in sess.opener.handlers:
        if isinstance(h, urllib.request.HTTPCookieProcessor):
            return "; ".join(f"{c.name}={c.value}" for c in h.cookiejar)
    return ""


class WS:
    def __init__(self, sess, path):
        raw = socket.create_connection(("127.0.0.1", 2443), timeout=15)
        self.s = _ctx.wrap_socket(raw, server_hostname="127.0.0.1")
        key = base64.b64encode(os.urandom(16)).decode()
        self.s.sendall((f"GET {path}?cols=80&rows=24 HTTP/1.1\r\nHost: 127.0.0.1:2443\r\nUpgrade: websocket\r\n"
                        f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n"
                        f"Origin: {ORIGIN}\r\nCookie: {cookies(sess)}\r\n\r\n").encode())
        head = b""
        while b"\r\n\r\n" not in head:
            b = self.s.recv(1)
            if not b:
                break
            head += b
        self.status = int(head.split(b" ", 2)[1]) if head else 0

    def _recv(self, n):
        b = b""
        while len(b) < n:
            c = self.s.recv(n - len(b))
            if not c:
                raise EOFError
            b += c
        return b

    def send(self, data, opcode=2):
        data = data.encode() if isinstance(data, str) else data
        mask = os.urandom(4)
        head = bytes([0x80 | opcode, 0x80 | len(data)])
        self.s.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def read_until(self, needle, timeout=20):
        out, end = b"", time.time() + timeout
        self.s.settimeout(timeout)
        try:
            while needle.encode() not in out and time.time() < end:
                b0, b1 = self._recv(2)
                n = b1 & 0x7F
                if n == 126:
                    n = struct.unpack(">H", self._recv(2))[0]
                elif n == 127:
                    n = struct.unpack(">Q", self._recv(8))[0]
                data = self._recv(n)
                if b0 & 0x0F == 2:
                    out += data
                if b0 & 0x0F == 8:
                    break
        except (EOFError, OSError):
            pass
        return out.decode(errors="replace")

    def close(self):
        try:
            self.send(struct.pack(">H", 1000), opcode=8)
            self.s.close()
        except OSError:
            pass


# The e2e admin has no two-factor sign-in.
st, r = api("POST", "/server/terminal/unlock", {"password": "e2e test password 42", "code": "123456"})
check(st == 409, "an admin without two-factor sign-in cannot unlock it", f"{st} {r}")

r = subprocess.run(["xcpctl", "admin", "create", "--username", USER], input=PW + "\n", capture_output=True, text=True)
check(r.returncode == 0, "a second admin", r.stderr)
a = Session()
a.login(USER, PW)
st, setup = a.call("POST", "/me/2fa/setup")
secret = setup["secret"]
st, r = a.call("POST", "/me/2fa/confirm", {"code": totp(secret)})
check(st == 200, "with an authenticator app", f"{st} {r}")

st, r = a.call("GET", "/server/terminal")
ws = WS(a, "/api/v1/server/terminal")
check(ws.status == 409, "the terminal needs unlocking first", str(ws.status))
next_step()
st, r = a.call("POST", "/server/terminal/unlock", {"password": PW, "code": "000000"})
check(st in (400, 401), "a wrong code is refused", f"{st} {r}")
st, r = a.call("POST", "/server/terminal/unlock", {"password": "not it", "code": totp(secret)})
check(st == 401, "a wrong password is refused", f"{st} {r}")
st, r = a.call("POST", "/server/terminal/unlock", {"password": PW, "code": totp(secret)})
check(st == 200 and r.get("expires_at"), "the password and a code unlock it", f"{st} {r}")

ws = WS(a, "/api/v1/server/terminal")
check(ws.status == 101, "the root terminal opens", str(ws.status))
ws.read_until("#", 10)
ws.send("echo uid=$(id -u) home=$HOME\n")
out = ws.read_until("home=/", 10)
check("uid=0 home=/root" in out, "it is root's shell", out[-300:])
ws.close()
time.sleep(1)
ws2 = WS(a, "/api/v1/server/terminal")
check(ws2.status == 409, "the next one needs a new confirmation", str(ws2.status))

st, r = api("GET", "/audit?action=terminal.root_open&limit=5")
check(any(e.get("actor") == USER and e["action"] == "terminal.root_open" for e in r["items"]), "opening is audited", str(r)[:300])
time.sleep(1)
st, r = api("GET", "/audit?action=terminal.root_close&limit=5")
check(len(r["items"]) >= 1, "and closing", str(r)[:300])
finish()
