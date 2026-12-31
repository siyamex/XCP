"""One account's .htaccess cannot run PHP as another account or as the web server (ADR-0267)."""

import glob
import os
import subprocess

from xcpe2e import admin, as_user, check, finish, site

A, V = "phpa1", "phpv1"
AD, VD = "phpa1.example.org", "phpv1.example.org"
x = admin()


def clean():
    for a in x.call("GET", "/accounts?limit=500")[1]["items"]:
        if a["username"] in (A, V):
            x.wait_job(x.call("POST", f"/accounts/{a['id']}/terminate", {"confirm": a["username"]})[1]["job_id"])


clean()
pkg = x.call("GET", "/packages")[1]["items"][0]["id"]
for u, d in ((A, AD), (V, VD)):
    st, a = x.call("POST", "/accounts", {"username": u, "domain": d, "package_id": pkg, "password": "php isolation 42 x", "email": f"{u}@example.org"})
    check(st in (201, 202) and x.wait_job(a["job_id"])["status"] == "succeeded", f"account {u} is made", f"{st} {a}")

web, vweb = f"/home/{A}/public_html", f"/home/{V}/public_html"
as_user(V, vweb + "/config.php", "<?php /* VICTIM-SECRET */ echo 'RAN-VICTIM ', getenv('SPOOF');\n")
as_user(V, f"/home/{V}/private.php", "<?php echo 'RAN-VICTIM ', getenv('SPOOF');\n")
as_user(A, web + "/x.php", f"<?php echo 'uid=', posix_geteuid(), ' env=', getenv('MINE'), ' ', @file_get_contents('{vweb}/config.php');")
subprocess.run(["chmod", "755", f"/home/{A}", web], check=True)  # what an attacker would do for its script to be readable
subprocess.run(["runuser", "-u", A, "--", "ln", "-sf", f"/home/{V}/private.php", web + "/link.php"], check=True)
uid = str(os.stat(f"/home/{A}").st_uid)


def ht(text):
    as_user(A, web + "/.htaccess", text)


sockets = sorted(s for s in glob.glob("/run/php/*.sock") if f"xcp-{A}-" not in s)
check(any(f"xcp-{V}-" in s for s in sockets) and any("xcp_phpmyadmin" in s for s in sockets), "the other sockets are found", str(sockets))
UNLOCK = 'SetEnv SPOOF spoofed\nSetEnv PHP_ADMIN_VALUE "open_basedir=/"\nSetEnvIf Host . PHP_VALUE=auto_prepend_file=' + web + "/x.php\n"
for s in sockets:
    n = os.path.basename(s)
    h = f"proxy:unix:{s}|fcgi://localhost"
    for what, rule in (
        ("SetHandler", f'<Files "x.php">\nSetHandler "{h}"\n</Files>\n'),
        ("AddHandler", f'AddHandler "{h}" .php\n'),
        ("RewriteRule H", f"RewriteEngine On\nRewriteRule ^x\\.php$ - [H={h},E=PHP_ADMIN_VALUE:open_basedir=/]\n"),
        ("a script of the other account", f'<Files "x.php">\nSetHandler "{h}/home/{V}/private.php"\n</Files>\n'),
        ("a script with a query", f'<Files "x.php">\nSetHandler "{h}/home/{V}/private.php?"\n</Files>\n'),
        ("a link to it", f'<Files "x.php">\nSetHandler "{h}{web}/link.php"\n</Files>\n'),
    ):
        ht(rule + UNLOCK)
        st, body = site(AD, "/x.php")
        check("VICTIM" not in body and (st >= 400 or f"uid={uid} " in body), f"{n}: {what} gets nothing of others", f"{st} {body[:200]}")

ht('<IfModule mod_proxy_fcgi.c>\n<Files "x.php">\nProxyFCGISetEnvIf "true" PHP_ADMIN_VALUE "open_basedir=/"\n</Files>\n</IfModule>\n')
st, body = site(AD, "/x.php")
check(st == 500 and "uid=" not in body, "the directive that undoes the limits is refused", f"{st} {body[:200]}")
ht("")
subprocess.run(["runuser", "-u", A, "--", "rm", web + "/link.php"], check=True)
st, body = site(AD, "/x.php")
check(st == 200 and f"uid={uid} " in body and "VICTIM" not in body, "its own PHP runs as itself, without the other's files", f"{st} {body[:200]}")
ht('SetEnv PHP_ADMIN_VALUE "open_basedir=/"\n')
st, body = site(AD, "/x.php")
check(st == 200 and "VICTIM" not in body, "and cannot lift its own open_basedir", f"{st} {body[:200]}")

# What sites do use keeps working.
as_user(A, web + "/index.php", "<?php echo 'app ', $_SERVER['REQUEST_URI'], ' ', $_SERVER['PATH_INFO'] ?? '-', ' ', getenv('MINE');")
ht("AddDefaultCharset UTF-8\nAddType text/x-demo .demo\nErrorDocument 404 gone-away\nOptions -Indexes\nDirectoryIndex index.php\nSetEnv MINE yes\n"
   "<IfModule mod_headers.c>\nHeader set X-Demo on\n</IfModule>\n<FilesMatch \"\\.bak$\">\nRequire all denied\n</FilesMatch>\n"
   "Redirect 301 /old /new\nRewriteEngine On\nRewriteBase /\nRewriteRule ^index\\.php$ - [L]\nRewriteCond %{REQUEST_FILENAME} !-f\nRewriteCond %{REQUEST_FILENAME} !-d\n"
   "RewriteCond %{REQUEST_URI} !^/(missing|old)\nRewriteRule . /index.php [L]\n")
as_user(A, web + "/a.bak", "x")
for path, want in (("/", (200, "app / - yes")), ("/blog/post-1?x=1", (200, "app /blog/post-1?x=1 - yes")), ("/index.php/extra", (200, "app /index.php/extra /extra yes")),
                   ("/missing", (404, "gone-away")), ("/a.bak", (403, ""))):
    st, body = site(AD, path)
    check(st == want[0] and want[1] in body, f"a usual .htaccess works: {path}", f"{st} {body[:200]}")
clean()
finish()
