#!/usr/bin/env python3
"""End-to-end test of the help address of the pages (USR-SUP-01, ADR-0113), run as root on a server where XCP is
installed: the admin sets it, the login page's branding and a signed-in view carry it, a save without it leaves it,
script and malformed addresses are refused, and an empty one removes it."""
from xcpe2e import admin, check, finish

s = admin()
api = s.call


def base():
    st, cur = api("GET", "/branding/settings")
    return {k: cur[k] for k in ("product_name", "color", "footer", "login_message", "custom_css")}


try:
    st, r = api("PUT", "/branding/settings", {**base(), "help_url": " https://docs.example.test/panel/ "})
    check(st == 200 and r["help_url"] == "https://docs.example.test/panel", "the address is saved without the final slash", f"{st} {r}")
    st, pub = api("GET", "/branding")
    check(st == 200 and pub["help_url"] == "https://docs.example.test/panel", "the login page's branding has it", f"{st} {pub}")
    st, me = api("GET", "/me/branding")
    check(st == 200 and me["help_url"] == "https://docs.example.test/panel", "and so does a signed-in view", f"{st} {me}")
    st, r = api("PUT", "/branding/settings", {**base(), "footer": "changed footer"})
    check(st == 200 and r["help_url"] == "https://docs.example.test/panel", "a save without it leaves it", f"{st} {r}")
    for bad in ("javascript:alert(1)", "ftp://x.example.test", "https://x.example.test/p?q=1", "https://x.example.test/p#f", "https://u:p@x.example.test/", "//x.example.test"):
        st, r = api("PUT", "/branding/settings", {**base(), "help_url": bad})
        check(st == 400, f"{bad} is refused", f"{st}")
    st, pub = api("GET", "/branding")
    check(pub["help_url"] == "https://docs.example.test/panel", "a refused one changes nothing", f"{pub}")
finally:
    api("PUT", "/branding/settings", {**base(), "footer": "", "help_url": ""})
st, pub = api("GET", "/branding")
check(pub["help_url"] == "", "an empty address removes it", f"{pub}")
finish()
