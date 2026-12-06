#!/usr/bin/env python3
"""End-to-end test of the web terminal (USR-ADV-03, ADR-0042), run as root on
a server where XCP is installed: a customer opens a WebSocket to the panel and
gets the account's login shell as the account's user in its home; resizing
reaches the terminal; a jailed shell stays jailed; accounts without a shell,
other customers' accounts, other sites' pages and a fourth terminal are
refused; the shell's end, closing the terminal and suspending the account end
the shell and what it started."""
import base64, json, os, socket, sqlite3, struct, subprocess, time, urllib.request

from xcpe2e import Session, _ctx, admin, check, finish

admin_session = admin()
api, wait_job = admin_session.call, admin_session.wait_job
PW = "terminal test password 12345"
ORIGIN = "https://127.0.0.1:2443"


def cookie_header(sess):
    for h in sess.opener.handlers:
        if isinstance(h, urllib.request.HTTPCookieProcessor):
            return "; ".join(f"{c.name}={c.value}" for c in h.cookiejar)
    return ""


class WS:
    """A minimal WebSocket client (RFC 6455) over the panel's TLS port."""

    def __init__(self, sess, account_id, cols=80, rows=24, origin=ORIGIN):
        raw = socket.create_connection(("127.0.0.1", 2443), timeout=15)
        self.s = _ctx.wrap_socket(raw, server_hostname="127.0.0.1")
        key = base64.b64encode(os.urandom(16)).decode()
        req = (f"GET /api/v1/accounts/{account_id}/terminal?cols={cols}&rows={rows} HTTP/1.1\r\n"
               f"Host: 127.0.0.1:2443\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
               f"Sec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n"
               f"Origin: {origin}\r\nCookie: {cookie_header(sess)}\r\n\r\n")
        self.s.sendall(req.encode())
        head = b""
        while b"\r\n\r\n" not in head:
            b = self.s.recv(1)
            if not b:
                break
            head += b
        self.status = int(head.split(b" ", 2)[1]) if head else 0
        self.body = ""
        if self.status != 101:
            self.s.settimeout(3)
            try:
                self.body = self.s.recv(4096).decode(errors="replace")
            except OSError:
                pass
            self.s.close()
        self.close_code = None
        self.exit = None

    def _recv(self, n):
        b = b""
        while len(b) < n:
            c = self.s.recv(n - len(b))
            if not c:
                raise EOFError
            b += c
        return b

    def send(self, data, opcode=2):
        if isinstance(data, str):
            data = data.encode()
        mask = os.urandom(4)
        n = len(data)
        head = bytes([0x80 | opcode])
        if n < 126:
            head += bytes([0x80 | n])
        elif n < 65536:
            head += bytes([0x80 | 126]) + struct.pack(">H", n)
        else:
            head += bytes([0x80 | 127]) + struct.pack(">Q", n)
        self.s.sendall(head + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))

    def resize(self, cols, rows):
        self.send(json.dumps({"type": "resize", "cols": cols, "rows": rows}), opcode=1)

    def frame(self):
        """One message: (opcode, payload); close frames set close_code."""
        b0, b1 = self._recv(2)
        n = b1 & 0x7F
        if n == 126:
            n = struct.unpack(">H", self._recv(2))[0]
        elif n == 127:
            n = struct.unpack(">Q", self._recv(8))[0]
        data = self._recv(n)
        op = b0 & 0x0F
        if op == 8:
            self.close_code = struct.unpack(">H", data[:2])[0] if len(data) >= 2 else 1005
            try:  # answer the close, as browsers do
                self.send(data[:2], opcode=8)
            except OSError:
                pass
        elif op == 9:
            self.send(data, opcode=10)
        elif op == 1:
            m = json.loads(data)
            if m.get("type") == "exit":
                self.exit = m.get("code")
        return op, data

    def read_until(self, needle, timeout=20):
        """Terminal output until needle shows up (or the end)."""
        out = b""
        self.s.settimeout(timeout)
        end = time.time() + timeout
        try:
            while needle.encode() not in out and time.time() < end:
                op, data = self.frame()
                if op == 2:
                    out += data
                if op == 8:
                    break
        except (EOFError, OSError):
            pass
        return out.decode(errors="replace")

    def wait_close(self, timeout=20):
        self.s.settimeout(timeout)
        end = time.time() + timeout
        try:
            while self.close_code is None and time.time() < end:
                self.frame()
        except (EOFError, OSError):
            pass
        return self.close_code

    def close(self):
        try:
            self.send(struct.pack(">H", 1000), opcode=8)
            self.s.close()
        except OSError:
            pass


def clean():
    st, existing = api("GET", "/accounts")
    for a in existing["items"]:
        if a["username"] in ("term1", "term2", "term3"):
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})
            wait_job(t["job_id"])
    st, pk = api("GET", "/packages")
    for p in pk["items"]:
        if p["name"] in ("Term full", "Term none", "Term jailed"):
            api("DELETE", f"/packages/{p['id']}")
    st, fl = api("GET", "/feature-lists")
    for f in fl["items"]:
        if f["name"] == "Term e2e":
            api("DELETE", f"/feature-lists/{f['id']}")


def procs(user, name):
    r = subprocess.run(["pgrep", "-u", user, "-x", name], capture_output=True, text=True)
    return r.stdout.split()


clean()
st, pk = api("GET", "/packages")
base = next(p for p in pk["items"] if p["name"] == "Default")
st, fls = api("GET", "/feature-lists")
features = next(f for f in fls["items"] if f["id"] == base["feature_list_id"])["features"]
st, fl = api("POST", "/feature-lists", {"name": "Term e2e", "features": sorted(set(features) | {"ssh"})})
pkgs = {}
for shell in ("full", "none", "jailed"):
    st, p = api("POST", "/packages", {"name": f"Term {shell}", "feature_list_id": fl["id"], "limits": dict(base["limits"], shell=shell)})
    pkgs[shell] = p["id"]
accts = {}
for user, shell in (("term1", "full"), ("term2", "jailed"), ("term3", "none")):
    st, a = api("POST", "/accounts", {"username": user, "domain": f"{user}.xcp.test", "package_id": pkgs[shell], "password": PW})
    j = wait_job(a["job_id"])
    check(j["status"] == "succeeded", f"account {user} ({shell} shell)", j.get("error", ""))
    accts[user] = a["id"]

customer = Session()
customer.login("term1", PW)

# The customer's shell, as the account's user, in its home.
ws = WS(customer, accts["term1"])
check(ws.status == 101, "the customer's terminal opens", f"{ws.status} {ws.body}")
ws.send("echo me=$(id -un) at=$(pwd) sum=$((6*7))\r")
out = ws.read_until("sum=42")
check("me=term1 at=/home/term1 sum=42" in out, "the shell runs as the account's user in its home", out[-300:])
ws.resize(101, 37)
time.sleep(0.3)
ws.send("echo size=$(stty size)\r")
out = ws.read_until("size=37 101")
check("size=37 101" in out, "resizing reaches the terminal", out[-300:])
ws.send("sleep 1000 &\r")
ws.read_until("]")
time.sleep(0.5)
check(len(procs("term1", "sleep")) == 1, "a job started in the terminal runs", str(procs("term1", "sleep")))
r = subprocess.run(["systemctl", "show", "-p", "ActiveState", "xcp-term@term1.service"], capture_output=True, text=True)
check("=active" in r.stdout, "the terminal runs in xcp-term@term1.service", r.stdout)

# A third and fourth: at most three at once.
more = [WS(customer, accts["term1"]) for _ in range(2)]
check(all(m.status == 101 for m in more), "three terminals at once", str([m.status for m in more]))
fourth = WS(customer, accts["term1"])
check(fourth.status == 409 and "too_many" in fourth.body, "a fourth terminal is refused", f"{fourth.status} {fourth.body[:200]}")
for m in more:
    m.close()

# Closing the terminal hangs up the shell and its jobs.
ws.close()
for _ in range(50):
    if not procs("term1", "sleep"):
        break
    time.sleep(0.2)
left = procs("term1", "sleep")
diag = [subprocess.run(["sh", "-c", f"ps -o pid,pgid,sid,stat,tty,cmd -p {p}; grep -E 'SigIgn|SigBlk' /proc/{p}/status"], capture_output=True, text=True).stdout for p in left]
check(not left, "closing the terminal ends what it started", " ".join(diag))

# The shell's end: exit code, then a normal close.
ws = WS(customer, accts["term1"])
ws.send("exit 3\r")
code = ws.wait_close()
check(ws.exit == 3 and code == 1000, "the shell's exit is passed on", f"exit={ws.exit} close={code}")

# Refusals.
bad = WS(customer, accts["term1"], origin="https://evil.example")
check(bad.status == 403, "another site's page is refused", f"{bad.status} {bad.body[:200]}")
bad = WS(customer, accts["term2"])
check(bad.status == 404, "another customer's account is refused", f"{bad.status}")
noshell = Session()
noshell.login("term3", PW)
bad = WS(noshell, accts["term3"])
check(bad.status == 409 and "no_shell" in bad.body, "an account without a shell is refused", f"{bad.status} {bad.body[:200]}")
anon = Session()
bad = WS(anon, accts["term1"])
check(bad.status == 401, "no session, no terminal", f"{bad.status}")

# The admin opens an admin-owned account's terminal.
ws = WS(admin_session, accts["term1"])
check(ws.status == 101, "the admin opens the account's terminal", f"{ws.status} {ws.body}")
ws.send("echo admin-as=$(id -un)\r")
check("admin-as=term1" in ws.read_until("admin-as=term1"), "the admin's terminal runs as the account's user")
ws.close()

# A jailed shell stays jailed.
# The jail starts as the account's own user, so that is the user to try it as: root may make
# namespaces where a user may not (Ubuntu 24.04 hosts such as GitHub's runners refuse unprivileged ones).
bw = subprocess.run(["runuser", "-u", "term2", "--", "/usr/bin/bwrap", "--ro-bind", "/", "/", "--unshare-pid", "--proc", "/proc", "true"], capture_output=True, cwd="/")
jailed = Session()
jailed.login("term2", PW)
ws = WS(jailed, accts["term2"])
check(ws.status == 101, "the jailed account's terminal opens", f"{ws.status} {ws.body}")
ws.send("echo J$((1+1)) homes=$(ls /home | tr '\\n' ,) users=$(wc -l < /etc/passwd) shadow=$(test -e /etc/shadow && echo yes || echo no) end\r")
out = ws.read_until("J2 ")  # the result, not the echoed command line
out += ws.read_until(" end", timeout=5)
if bw.returncode != 0:
    print("NOTE bubblewrap cannot make namespaces here; jail checks skipped:", bw.stderr.decode()[:200])
else:
    check("homes=term2, users=3 shadow=no" in out, "the web terminal's shell is jailed", repr(out[-300:]))
ws.close()

# Suspending the account ends its open terminals.
ws = WS(customer, accts["term1"])
check(ws.status == 101, "a terminal before suspending")
st, j = api("POST", f"/accounts/{accts['term1']}/suspend", {"reason": "terminal test"})
wait_job(j["job_id"])
code = ws.wait_close(timeout=90)
check(code is not None and code != 1000, "suspending the account closes its terminal", f"close={code}")
bad = WS(customer, accts["term1"])
check(bad.status in (401, 409), "a suspended account gets no terminal", f"{bad.status} {bad.body[:200]}")
r = subprocess.run(["systemctl", "show", "-p", "ActiveState", "xcp-term@term1.socket"], capture_output=True, text=True)
check("=inactive" in r.stdout or "=failed" in r.stdout, "the terminal socket is stopped while suspended", r.stdout)

# Audit: every terminal opened and closed, with how it ended.
time.sleep(6)  # the last close is recorded once its WebSocket is closed
db = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
rows = dict(db.execute("SELECT action, COUNT(*) FROM audit_events WHERE account_id = ? AND action LIKE 'terminal.%' GROUP BY action", (accts["term1"],)).fetchall())
reasons = {json.loads(d).get("reason") for (d,) in db.execute("SELECT details FROM audit_events WHERE account_id = ? AND action = 'terminal.close'", (accts["term1"],))}
db.close()
check(rows.get("terminal.open", 0) >= 6 and rows.get("terminal.open") == rows.get("terminal.close"), "opening and closing terminals are in the audit log", str(rows))
check({"closed", "exited"} <= reasons, "the audit log says how terminals ended", str(reasons))

clean()
finish()
