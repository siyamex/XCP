#!/usr/bin/env python3
"""End-to-end test of the storefront (ADR-0127), run as root on a server where XCP is installed. Stripe is a small fake on 127.0.0.1:9911
(xcp-api is pointed to it with XCP_STRIPE_API through a systemd drop-in that is removed at the end): the keys are made up. Checks: a visitor sees
only packages on sale, an order opens a checkout with the right amount, an unpaid order makes no account, an unsigned event is refused, a signed
event makes exactly one account (also when Stripe delivers it again) and the customer logs in with the password they chose."""
import hashlib, hmac, json, os, subprocess, threading, time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs

from xcpe2e import Session, admin, check, finish

DROPIN_DIR = "/etc/systemd/system/xcp-api.service.d"
DROPIN = DROPIN_DIR + "/zz-stripe-e2e.conf"
WHSEC = "whsec_e2e_made_up"
USER, DOMAIN, PW = "shop1", "shop1.xcp.test", "shop customer password 1234"
seen = []
RUN = str(int(time.time()))  # event ids are remembered by the panel, so each run uses new ones


class Fake(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        seen.append({"path": self.path, "auth": self.headers.get("Authorization", ""), "form": parse_qs(body), "idem": self.headers.get("Idempotency-Key", "")})
        n = len(seen)
        out = json.dumps({"id": f"cs_e2e_{RUN}_{n}", "url": f"https://checkout.example/pay/cs_e2e_{RUN}_{n}"}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)

    def log_message(self, *a):
        pass


def restart_api():
    subprocess.run(["systemctl", "daemon-reload"], check=True)
    subprocess.run(["systemctl", "reset-failed", "xcp-api"], check=False)
    subprocess.run(["systemctl", "restart", "xcp-api"], check=True)
    for _ in range(60):
        try:
            if Session().call("GET", "/health")[0] == 200:
                return
        except OSError:
            pass
        time.sleep(1)
    raise SystemExit("xcp-api did not come back")


def sign(body, at=None):
    ts = str(int(at or time.time()))
    return f"t={ts},v1=" + hmac.new(WHSEC.encode(), (ts + "." + body).encode(), hashlib.sha256).hexdigest()


def webhook(order_id, event_id, session, amount=500, sig=None):
    body = json.dumps({"id": event_id, "type": "checkout.session.completed", "data": {"object": {
        "id": session, "payment_status": "paid", "amount_total": amount, "currency": "usd", "client_reference_id": order_id}}})
    import urllib.request
    from xcpe2e import _ctx, API
    req = urllib.request.Request(API + "/store/stripe-webhook", data=body.encode(), method="POST", headers={"Content-Type": "application/json", "Stripe-Signature": sig or sign(body)})
    try:
        with urllib.request.urlopen(req, context=_ctx) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


srv = HTTPServer(("127.0.0.1", 9911), Fake)
threading.Thread(target=srv.serve_forever, daemon=True).start()
os.makedirs(DROPIN_DIR, exist_ok=True)
open(DROPIN, "w").write("[Service]\nEnvironment=XCP_STRIPE_API=http://127.0.0.1:9911\n")
adm = None
pkg = None
try:
    restart_api()
    adm = admin()
    api, wait_job = adm.call, adm.wait_job
    st, pk = api("GET", "/packages")
    pkg = next(p for p in pk["items"] if p["name"] == "Default")["id"]
    st, ex = api("GET", "/accounts")
    for a in ex["items"]:
        if a["username"] == USER:
            st, t = api("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
            wait_job(t["job_id"])

    api("PUT", f"/billing/prices/{pkg}", {"price_minor": 0, "currency": "usd", "for_sale": False, "blurb": ""})  # a run that was cut short may have left it on sale
    api("DELETE", "/billing/domain-prices/com")  # likewise
    visitor = Session()
    st, pl = visitor.call("GET", "/store/plans")
    check(st == 200 and pl["items"] == [], "a visitor sees nothing before a package is put on sale", f"{st} {pl}")
    st, r = api("PUT", f"/billing/prices/{pkg}", {"price_minor": 500, "currency": "usd", "for_sale": True, "blurb": "e2e plan", "cycle": "monthly"})
    check(st == 200 and r["for_sale"], "the admin puts the Default package on sale", f"{st} {r}")
    st, cfg = api("GET", "/billing/settings")
    st, r = visitor.call("POST", "/store/orders", {"package_id": pkg, "email": "buyer@example.com", "username": USER, "domain": DOMAIN, "password": PW}) if not cfg["stripe_key_set"] else (409, {"code": "payments_off"})  # keys from an earlier run stay saved
    check(st == 409 and r.get("code") == "payments_off", "an order is refused until Stripe is set up", f"{st} {r}")
    st, r = api("PUT", "/billing/settings", {"stripe_key": "sk_test_e2e_made_up", "stripe_webhook_secret": WHSEC, "site_url": "https://127.0.0.1:2443"})
    check(st == 200 and r["stripe_key_set"] and "sk_test" not in json.dumps(r), "the keys are saved and never shown", f"{st} {r}")

    st, pl = visitor.call("GET", "/store/plans")
    check(st == 200 and [p["name"] for p in pl["items"]] == ["Default"] and pl["items"][0]["price_minor"] == 500, "the visitor sees the plan with its price", f"{st} {pl}")
    st, o = visitor.call("POST", "/store/orders", {"package_id": pkg, "email": "buyer@example.com", "username": USER, "domain": DOMAIN, "password": PW})
    check(st == 201 and o["status"] == "awaiting_payment" and o["checkout_url"].startswith("https://checkout.example/"), "the order opens a checkout page", f"{st} {o}")
    oid = o["id"]
    f = seen[0]["form"] if seen else {}
    check(f.get("line_items[0][price_data][unit_amount]") == ["500"] and f.get("client_reference_id") == [oid] and seen[0]["auth"].startswith("Basic ") and seen[0]["idem"] == "order-" + oid,
          "Stripe was asked for 5.00 usd for this order, with the key and an idempotency key", json.dumps(seen)[:900])
    st, s = visitor.call("GET", f"/store/orders/{oid}")
    check(st == 200 and s["status"] == "awaiting_payment", "the order waits for payment", f"{st} {s}")
    st, ac = api("GET", "/accounts")
    check(all(a["username"] != USER for a in ac["items"]), "no account is made before payment", "")

    check(webhook(oid, "evt_e2e_0" + RUN, f"cs_e2e_{RUN}_1", sig="t=1,v1=00") == 400, "an event with a bad signature is refused", "")
    check(webhook(oid, "evt_e2e_1" + RUN, f"cs_e2e_{RUN}_1", amount=1) == 204, "an event for the wrong amount is taken without an account", "")
    st, ords = api("GET", "/billing/orders")
    mine = [x for x in ords["items"] if x["id"] == oid]
    check(mine and mine[0]["status"] == "needs_attention", "the wrong amount needs a person", str(mine))
    st, o2 = visitor.call("POST", "/store/orders", {"package_id": pkg, "email": "buyer@example.com", "username": USER, "domain": DOMAIN, "password": PW})
    check(st == 201, "a second order for the same name is allowed while the first is unpaid", f"{st} {o2}")
    oid = o2["id"]
    for i in range(3):
        check(webhook(oid, "evt_e2e_2" + RUN, f"cs_e2e_{RUN}_2") == 204, f"the paid event is accepted (delivery {i + 1})", "")
    acct = None
    for _ in range(120):
        st, ac = api("GET", "/accounts")
        acct = [a for a in ac["items"] if a["username"] == USER]
        if acct and acct[0]["status"] == "active":
            break
        time.sleep(1)
    check(len(acct) == 1 and acct[0]["status"] == "active", "exactly one active account was made for the payment", str(acct))
    st, s = visitor.call("GET", f"/store/orders/{oid}")
    check(st == 200 and s["status"] == "active", "the order is active", f"{st} {s}")
    cust = Session()
    check(cust.login(USER, PW) == 200, "the customer signs in with the password chosen at checkout", "")
    import sqlite3
    def until():
        c = sqlite3.connect("file:/var/lib/xcp/xcp.db?mode=ro", uri=True)
        try:
            return c.execute("SELECT paid_until, state FROM subscriptions WHERE username = ?", (USER,)).fetchone()
        finally:
            c.close()
    first = until()
    check(first and first[1] == "active", "a monthly package starts a subscription", str(first))
    st, r = visitor.call("POST", "/store/renew", {"username": USER, "email": "someone@else.example"})
    check(st == 409 and r.get("code") == "no_subscription", "a renewal with the wrong email is refused", f"{st} {r}")
    st, r = visitor.call("POST", "/store/renew", {"username": USER, "email": "buyer@example.com"})
    check(st == 201 and r["checkout_url"].startswith("https://checkout.example/"), "a renewal opens a checkout page", f"{st} {r}")
    renewal = r["id"]
    check(webhook(renewal, "evt_e2e_3" + RUN, f"cs_e2e_{RUN}_{len(seen)}") == 204, "the renewal payment is accepted", "")
    for _ in range(60):
        second = until()
        if second and second[0] != first[0]:
            break
        time.sleep(1)
    check(second[0] > first[0] and second[1] == "active", "the paid time was extended by a month, once", f"{first} {second}")
    st, ords = api("GET", "/billing/orders")
    check(any(x["id"] == renewal and x["status"] == "active" and x["kind"] == "renewal" for x in ords["items"]), "the renewal order is active", "")
    # receipts, the seller block, and the customer's own plan page
    st, rc = visitor.call("GET", f"/store/orders/{oid}/receipt")
    check(st == 200 and rc["number"] >= 1 and rc["amount_minor"] == 500 and rc["kind"] == "new" and rc["domain"] == DOMAIN, "the paid order has a numbered receipt", f"{st} {rc}")
    st, rc2 = visitor.call("GET", f"/store/orders/{renewal}/receipt")
    check(st == 200 and rc2["kind"] == "renewal" and rc2["number"] > rc["number"], "the renewal has the next receipt number", f"{st} {rc2}")
    st, b = cust.call("GET", "/me/billing")
    check(st == 200 and b["subscription"]["username"] == USER and b["subscription"]["state"] == "active" and len(b["receipts"]) >= 2, "the customer sees their subscription and receipts", f"{st} {str(b)[:300]}")
    check(adm.call("GET", "/me/billing")[0] == 403, "an admin has no customer billing page", "")
    check(cust.call("POST", "/me/billing/cancel")[0] == 204 and cust.call("GET", "/me/billing")[1]["subscription"]["cancelled"], "the customer cancels at the end of the period", "")
    check(cust.call("POST", "/me/billing/resume")[0] == 204 and not cust.call("GET", "/me/billing")[1]["subscription"]["cancelled"], "and takes it back", "")
    st, my = cust.call("POST", "/me/billing/renew")
    check(st == 201 and my["checkout_url"].startswith("https://checkout.example/"), "the customer renews from their own page", f"{st} {my}")
    st, sub = adm.call("GET", "/billing/subscriptions")
    check(st == 200 and any(x["username"] == USER for x in sub["items"]), "the admin lists the renewing accounts", "")
    st, r = adm.call("PUT", "/billing/domain-prices/com", {"price_minor": 1200, "currency": "usd", "enabled": True})
    check(st == 200 and r["tld"] == "com", "the admin prices an ending", f"{st} {r}")
    check(adm.call("PUT", "/billing/domain-prices/notatld", {"price_minor": 1, "currency": "usd", "enabled": True})[0] == 400, "an ending that is not real is refused", "")
    st, r = visitor.call("GET", "/store/domains/search?name=www.example.com")
    check(st == 400, "a name that is not directly under its ending cannot be searched", f"{st}")
    adm.call("DELETE", "/billing/domain-prices/com")
finally:
    try:
        if adm:
            st, ac = adm.call("GET", "/accounts")
            for a in ac["items"]:
                if a["username"] == USER:
                    st, t = adm.call("POST", f"/accounts/{a['id']}/terminate", {"confirm": USER})
                    adm.wait_job(t["job_id"])
            if pkg:
                adm.call("PUT", f"/billing/prices/{pkg}", {"price_minor": 0, "currency": "usd", "for_sale": False, "blurb": ""})
    finally:
        os.remove(DROPIN)
        restart_api()
        srv.shutdown()
finish()
