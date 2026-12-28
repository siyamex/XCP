# ADR-0210: Payment gateways through a bridge

- Status: accepted
- Date: 2026-12-28
- Feature: M5 pluggable gateway architecture, M15 payment gateway modules (P0)

## Context

Stripe, PayPal and bank transfers are built into the billing package. Supporting another gateway (Razorpay, Mollie, Paystack, a
local bank's card page) meant changing that package and shipping a new XCP. XCP is one Go binary, so gateways cannot be PHP files
dropped into a folder, as in WHMCS.

## Decision

A store can add up to ten **gateways of its own**. Each gateway is a small web service, the bridge, written in any language and run
anywhere. It talks to the payment provider on one side and to XCP on the other. The admin, or a reseller for their own store, saves
four things on the billing settings page:

- an **ID**, which is also the payment method on invoices, payments and reports;
- the **name** buyers see on the "Pay with …" button;
- the bridge's **address**: https://, or http:// on this server only (localhost, 127.0.0.1);
- a **shared secret** of at least 16 characters. It is sealed and never shown again.

### The protocol

Every message, in both directions, is a JSON POST signed like Stripe's events. The header is
`X-XCP-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, t + "." + body)>`, and a message more than five minutes old is
refused.

**XCP to the bridge** (the saved address):

- `{"action":"pay","invoice","amount_minor","currency","email","description","return_url","callback_url"}`. The bridge answers
  `{"url":"https://…"}`, the page where the buyer pays.
- `{"action":"refund","invoice","reference","amount_minor","currency","idempotency_key"}`. The bridge answers `{"reference":"…"}`.
  The same key must give the same refund.

Any answer other than 2xx is an error. The error is shown to the admin; the buyer sees only "pay by another way".

**The bridge to XCP:** `POST /api/v1/store/gateways/{id}/callback` with
`{"event_id","invoice","status":"paid","amount_minor","currency","reference"}`.

- The invoice in the body picks the store, and the store's gateway gives the secret.
- A paid event is handled like Stripe's: the same event twice counts once.
- If the amount or currency is not what is due, the invoice goes to "needs attention" for a person.
- Any other status changes nothing.
- The reference is kept and sent back with refunds.

### Refunds

Refunds go back the way the money came, as with Stripe and PayPal. Any rest goes to credit.

### Resellers

A reseller's bridge must be on a public address. The connection is refused otherwise, so a reseller cannot make the panel call its
own network.

## Consequences

- A new gateway needs no new XCP, only a bridge of perhaps a hundred lines.
- A built-in gateway is not a bridge. Stripe and PayPal stay as they are; moving them behind the bridge would only add risk.
- No bridge for a real provider ships with XCP. The protocol is tested against a fake bridge (`TestCustomGateway`).
- shortcut: there is no recurring "card on file" charge through a bridge. Renewals raise an invoice that the buyer pays through the
  gateway, as with PayPal. Add a "charge" action if a provider with saved cards is wanted.
