# Writing a module for XCP

XCP is one Go binary, and it loads no code into itself: no PHP files in a folder, no Go plugins. A module is a small web
service of your own, in any language, that XCP talks to over signed HTTPS. It can run on the same server (on
`http://127.0.0.1`) or anywhere else. A module that crashes or misbehaves cannot take the panel down or read its database.

To add a page to the panel instead, write a [plugin](plugins.md). To drive XCP from outside, use its API with a token (the
panel, API explorer) or the ready modules for WHMCS and FOSSBilling (the panel, Marketplace, Billing modules).

There are five kinds:

| Kind | XCP calls it to | Set up under | Decision |
|---|---|---|---|
| Payment gateway bridge | take a payment, refund one | Billing, settings, Payment gateways | ADR-0210 |
| Registrar bridge | register, renew, transfer and manage domains | Billing, settings, Domain registrar (or Registrars for some TLDs) | ADR-0211, ADR-0223, ADR-0224 |
| Product module | set up, renew and end a product that is not hosting (a licence, a VPS, an SSL certificate) | Billing, products, Add-ons, "Delivered: by a module" | ADR-0230 |
| Webhook receiver | hear about events (an order paid, an account made, ...) | Webhooks | ADR-0105, ADR-0190 |
| Server hook | run a program on the server before or after an account is made, suspended or removed; a pre-hook can refuse | `/etc/xcp/hooks/<event>.pre.d/` and `.post.d/`, listed under Settings, Hooks | ADR-0094 |

A reseller can add payment gateways and webhooks for their own store and accounts. Only the admins set registrars.

## Signing

Gateway and registrar bridges share one secret with XCP: at least 16 characters, saved on the settings page and never
shown again. Every message in either direction is a JSON `POST` with the header

```
X-XCP-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, t + "." + body)>
```

Check it over the exact bytes received, compare in constant time, and refuse a `t` more than five minutes from now. XCP
does the same with what a bridge sends back.

Answer with `2xx` and a JSON object. Anything else is an error: XCP shows the body (up to 200 characters) to the admin
and, for a payment, offers the buyer another way to pay.

Webhooks are signed differently, as most webhook senders do: `X-XCP-Signature: sha256=<hex HMAC-SHA256(secret, body)>`,
with `X-XCP-Event` and `X-XCP-Delivery` (the delivery id, the same on a retry).

Server hooks are programs, not web services: `xcp-agent` runs them as root with the event as JSON on standard input
(`event`, `phase`, `at`, `actor`, `data`; never a password). A pre-hook that exits non-zero, or takes more than ten
seconds, stops the action (`409 blocked_by_hook`), with its first line of output as the reason. Only someone with root on the server can put them there.

## A payment gateway bridge

XCP sends:

| action | fields | answer |
|---|---|---|
| `pay` | `invoice`, `amount_minor`, `currency`, `email`, `description`, `return_url`, `callback_url` | `{"url": "<the page where the buyer pays>"}` |
| `refund` | `invoice`, `reference`, `amount_minor`, `currency`, `idempotency_key` | `{"reference": "<the refund's id>"}`: the same key must give the same refund |

When the buyer has paid, the bridge posts to `callback_url` (`/api/v1/store/gateways/<id>/callback`):

```json
{"event_id": "evt-1", "invoice": "<invoice id>", "status": "paid", "amount_minor": 1200, "currency": "usd", "reference": "<the payment's id>"}
```

The invoice is paid once, and only if the amount and currency are what is due. `"status": "failed"` with a `reason`
emails the buyer that the payment did not go through.

## A registrar bridge

Namecheap, Name.com, Openprovider, Porkbun and Spaceship are built in (Marketplace, Registrars and payments). A bridge is for
any other.

XCP sends one `action` per request; `domain` is lower case, `contact` is
`{"name", "company", "address", "city", "region", "postcode", "country", "phone"}` (country as two letters, phone as
`+1.5555551234`).

| action | fields | answer |
|---|---|---|
| `register` | `domain`, `years`, `contact`, `email`, `nameservers` (empty: the registrar's own) | `{}` |
| `renew` | `domain`, `years` | `{}` |
| `transfer` | `domain`, `years`, `auth_code`, `contact`, `email` | `{}` once the transfer is asked for |
| `get_nameservers` | `domain` | `{"nameservers": ["ns1...", "ns2..."]}` |
| `set_nameservers` | `domain`, `nameservers` | `{}` |
| `info` | `domain` | `{"expires_at": "2031-06-30T00:00:00Z", "status": "ok", "locked": true, "privacy": false}` |
| `set_lock` | `domain`, `locked` | `{}` |
| `set_privacy` | `domain`, `privacy`, `email` (where hidden mail is forwarded) | `{}` |
| `get_auth_code` | `domain` | `{"auth_code": "..."}` |
| `set_contact` | `domain`, `contact`, `email` | `{}` |

`info` is asked once a day for each domain at the bridge; its `expires_at` replaces the panel's own end date. An action
your registrar cannot do should answer an error with a clear message, such as `409 this registrar has no API for
transfer codes`: the customer then sees it and asks you.

The main registrar takes every TLD. Under **Registrars for some TLDs** you can add up to ten more bridges, each with the
TLDs it takes (`mv`, `com.mv`); their domains are recorded as `bridge:<name>`.

## A product module

An add-on delivered "by a module" has its own address and secret, and is signed the same way. XCP posts:

| action | when | answer |
|---|---|---|
| `create` | the customer paid for it the first time | `{"detail": "..."}`: what the customer is shown (a licence key, login details); may be empty |
| `renew` | a renewal was paid | `{}`, or a new `detail` |
| `terminate` | it was stopped by the customer, or not paid after the grace days | `{}` |

Every request has `id` (the customer's copy of the product, stable across renewals), `product` (the add-on's id),
`name`, `account_id`, `username` and `email`. A failed `create` shows the product as delayed to the customer and lists it
under **Billing, orders, To deliver**, where staff call the module again. A product "delivered by hand" is listed there
too, and staff type what the customer is given. Webhooks get `service.pending` for each of those.

## A minimal registrar bridge in Python

Standard library only; put it behind your web server with TLS, or run it on `127.0.0.1`.

```python
import hashlib, hmac, json, os, time
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = os.environ["XCP_BRIDGE_SECRET"].encode()

def signature(body: bytes, t: int) -> str:
    mac = hmac.new(SECRET, str(t).encode() + b"." + body, hashlib.sha256).hexdigest()
    return f"t={t},v1={mac}"

def verified(body: bytes, header: str) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(",") if "=" in p)
    try:
        t = int(parts["t"])
    except (KeyError, ValueError):
        return False
    return abs(time.time() - t) <= 300 and hmac.compare_digest(signature(body, t), header)

class Bridge(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if not verified(body, self.headers.get("X-XCP-Signature", "")):
            return self.answer(401, {"error": "bad signature"})
        req = json.loads(body)
        action, domain = req["action"], req.get("domain", "")
        if action == "info":
            # ask your registrar here
            return self.answer(200, {"expires_at": "2031-06-30T00:00:00Z", "status": "ok", "locked": True, "privacy": False})
        if action in ("register", "renew", "set_lock", "set_privacy", "set_nameservers", "set_contact"):
            # do it at your registrar here; raise or answer 4xx/5xx with a message if it refuses
            return self.answer(200, {})
        return self.answer(409, {"error": f"{action} is not supported by this registrar"})

    def answer(self, code, obj):
        out = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)

HTTPServer(("127.0.0.1", 8710), Bridge).serve_forever()
```

Save it in XCP as a registrar bridge with the address `http://127.0.0.1:8710/` and the same secret.

## Testing a module

- Try every action with the registrar's or provider's sandbox before real money or domains.
- Billing, logs, Gateway log shows each request XCP made to a payment bridge and what came back.
- A registrar bridge's errors are on the order (needs attention) or, for the daily check, on the domain in the admin's
  domain list.

## Sharing a module

A module runs on its owner's server, so it is not in the marketplace. Publish it in a repository of your own, with how to
run it and which actions it supports, and open a pull request that adds a line to the list below.

| Module | Kind | Where |
|---|---|---|
| none yet | | |

A module that goes *into* a billing system (as WHMCS and FOSSBilling do) belongs in `integrations/<system>/`; see
[CONTRIBUTING.md](../../CONTRIBUTING.md).
