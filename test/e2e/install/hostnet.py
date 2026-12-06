#!/usr/bin/env python3
"""End-to-end test of the server's DNS resolvers (ADM-SRV-03) and network
time (ADM-SRV-04), run as root on a server where XCP is installed. Both are
put back as they were."""
import os, shutil, subprocess, time

from xcpe2e import Session, admin, check, finish

admin_session = admin()
api = admin_session.call
RES = "/etc/systemd/resolved.conf.d/xcp.conf"
NTP = "/etc/systemd/timesyncd.conf.d/xcp.conf"


def sh(*args):
    return subprocess.run(args, capture_output=True, text=True).stdout


st, r0 = api("GET", "/server/resolvers")
check(st == 200 and isinstance(r0["in_use"], list), "the resolvers in use", str(r0))
st, t0 = api("GET", "/server/time")
check(st == 200 and t0["timezone"], "the clock's state", str(t0))
# A minimal image (a container) has no systemd-resolved or systemd-timesyncd: then the server says so.
HAVE_RES = shutil.which("resolvectl") is not None
HAVE_NTP = bool(t0["available"])
if not HAVE_RES:
    print("NOTE no systemd-resolved here: its changes are refused, not tried")
if not HAVE_NTP:
    print("NOTE no systemd-timesyncd here: its changes are refused, not tried")

st, r = api("PUT", "/server/resolvers", {"servers": ["dns.google"]})
check(st == 400, "a resolver must be an address", f"{st} {r}")
st, r = api("PUT", "/server/resolvers", {"servers": ["1.1.1.1\nDNSSEC=no"]})
check(st == 400, "no new line gets in", f"{st}")
st, r = api("PUT", "/server/resolvers", {"servers": ["9.9.9.9", "149.112.112.112"]})
if HAVE_RES:
    check(st == 200 and r["configured"] == ["9.9.9.9", "149.112.112.112"], "the admin sets two resolvers", f"{st} {r}")
    check(os.path.exists(RES) and "DNS=9.9.9.9 149.112.112.112" in open(RES).read(), "in a systemd-resolved drop-in")
    time.sleep(1)
    check("9.9.9.9" in sh("resolvectl", "dns"), "systemd-resolved uses them", sh("resolvectl", "dns"))
else:
    check(st == 409 and r.get("code") == "not_installed" and not os.path.exists(RES), "without systemd-resolved the change is refused and nothing is written", f"{st} {r}")

st, t = api("PUT", "/server/time", {"enabled": True, "servers": ["bad name"]})
check(st == 400, "a time server must be a name or address", f"{st}")
if HAVE_NTP:
    st, t = api("PUT", "/server/time", {"enabled": False, "servers": ["time.cloudflare.com"]})
    check(st == 200 and not t["enabled"] and t["servers"] == ["time.cloudflare.com"], "the admin turns network time off with a server", f"{st} {t}")
    check("NTP=no" in sh("timedatectl", "show"), "timedatectl says it is off")
    check(os.path.exists(NTP) and "NTP=time.cloudflare.com" in open(NTP).read(), "the server is in a timesyncd drop-in")
    st, t = api("PUT", "/server/time", {"enabled": True, "servers": ["time.cloudflare.com"]})
    check(st == 200 and t["enabled"], "and on again", f"{st} {t}")
    time.sleep(2)
    check("NTP=yes" in sh("timedatectl", "show"), "timedatectl says it is on")

else:
    st, t = api("PUT", "/server/time", {"enabled": True, "servers": ["time.cloudflare.com"]})
    check(st == 409 and t.get("code") == "not_installed" and not os.path.exists(NTP), "without systemd-timesyncd the change is refused and nothing is written", f"{st} {t}")

user = Session()
st, _ = user.call("GET", "/server/time")
check(st == 401, "signed out, nothing", f"{st}")

# Put both back.
st, r = api("PUT", "/server/resolvers", {"servers": r0["configured"]})
check(st == 200 and r["configured"] == r0["configured"], "the resolvers are as before", str(r))
if not r0["configured"]:
    check(not os.path.exists(RES), "the drop-in is gone")
if HAVE_NTP:
    st, t = api("PUT", "/server/time", {"enabled": t0["enabled"], "servers": t0["servers"]})
    check(st == 200 and t["enabled"] == t0["enabled"] and t["servers"] == t0["servers"], "network time is as before", str(t))
st, a = api("GET", "/audit?action=server.&limit=20")
expected = ({"server.resolvers"} if HAVE_RES else set()) | ({"server.time"} if HAVE_NTP else set())  # a refused change is not audited
check(expected <= {e["action"] for e in a["items"]}, "what was changed is audited", str([e["action"] for e in a["items"]]))
finish()
