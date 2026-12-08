#!/usr/bin/env python3
"""End-to-end test of the installer's server profiles (ADM-SRV-09, ADR-0092), run
as root on a server where XCP is installed. Dry runs only: nothing is changed.
Each profile plans exactly its roles; a --no-* flag takes a role out of a
profile; an unknown profile fails before anything runs."""
import subprocess

from xcpe2e import check, finish

XI = "/opt/xcp/xcp-install"
ROLES = {"web": "web server", "dns": "DNS server", "db": "database server", "mail": "mail server", "ftp": "FTP server"}
WANT = {
    "minimal": set(),
    "web": {"web", "db", "ftp"},
    "mail": {"mail"},
    "dns": {"dns"},
    "full": {"web", "db", "ftp", "mail", "dns"},
}


def run(*args):
    return subprocess.run([XI, "--from", "/opt/xcp", "--hostname", "panel.xcp.test", "--dry-run", *args], capture_output=True, text=True)


def planned(out):
    """The roles whose section is not 'skipped'."""
    got, section = set(), None
    for line in out.splitlines():
        if line.startswith("==> "):
            section = next((r for r, name in ROLES.items() if name in line), None)
        elif section and line.strip() and "skipped" not in line:
            got.add(section)
    return got


r = subprocess.run([XI, "--profile", "list"], capture_output=True, text=True)
check(r.returncode == 0 and all(n in r.stdout for n in WANT), "the profiles are listed", r.stdout[:200])

for name, roles in WANT.items():
    r = run("--profile", name)
    check(r.returncode == 0 and planned(r.stdout) == roles, f"profile {name} plans {sorted(roles) or 'no roles'}", f"{r.returncode} {sorted(planned(r.stdout))} {r.stderr[:150]}")

r = run("--profile", "FULL")
check(r.returncode == 0 and planned(r.stdout) == WANT["full"], "profile names are case-insensitive")

r = run("--profile", "full", "--no-mail", "--no-dns")
check(planned(r.stdout) == {"web", "db", "ftp"}, "a --no-* flag takes a role out of a profile", str(sorted(planned(r.stdout))))

r = run("--no-mail")
check(planned(r.stdout) == {"web", "db", "ftp", "dns"}, "without a profile the --no-* flags work as before", str(sorted(planned(r.stdout))))

r = run("--profile", "everything")
check(r.returncode != 0 and "unknown profile" in r.stderr and "==>" not in r.stdout, "an unknown profile fails before anything runs", f"{r.returncode} {r.stderr[:200]}")
finish()
