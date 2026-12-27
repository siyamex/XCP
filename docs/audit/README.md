# XCP audit against a WHMCS-level hosting business platform (2026-12-27)

This folder is a read-only audit of the code at the commit named in FEATURE_COMPLETENESS.json. No source code was changed for it.

## The one thing to know first

XCP is a hosting control panel (like cPanel) with a store built in. WHMCS is a billing and customer system that drives other control panels.
Many of the gaps below come from that difference, not from unfinished work:

- **A customer is a hosting account.** Each login points to one hosting account (`logins.account_id`), and each account has one
  recurring service (`subscriptions.account_id` is the primary key). A person with two websites has two logins. WHMCS has one client
  with many services, domains and contacts.
- **An invoice is an order.** The `orders` table is the invoice table. A payment is a set of columns on that row (`method`, `paid_at`,
  `payment_intent`), not a row of its own, so one invoice has one payment.
- **XCP provisions itself.** Paid orders create accounts on this server through XCP's own agent. Nothing drives cPanel, DirectAdmin or
  Plesk. The integrations go the other way: WHMCS and FOSSBilling can drive XCP (`integrations/`).

Becoming a full WHMCS alternative needs the first two changed: a client record that owns services, and a transactions table. Both are
decisions for the owner; the roadmap shows where they fit.

## Files

| File | What it holds |
|---|---|
| [MASTER_FEATURE_AUDIT.md](MASTER_FEATURE_AUDIT.md) | Every feature asked about, with status, evidence, tables and endpoints |
| [FEATURE_COMPLETENESS.json](FEATURE_COMPLETENESS.json) | The same list, machine-readable (both come from one list, so they agree) |
| [MISSING_FEATURES.md](MISSING_FEATURES.md) | What is missing or partial, grouped by how much it blocks selling hosting |
| [BROKEN_FUNCTIONALITY.md](BROKEN_FUNCTIONALITY.md) | What exists but behaves wrongly |
| [WORKFLOW_AUDIT.md](WORKFLOW_AUDIT.md) | The six business workflows, step by step |
| [ARCHITECTURE_AUDIT.md](ARCHITECTURE_AUDIT.md) | How the system is built, its weak spots and the changes it needs |
| [SECURITY_AUDIT.md](SECURITY_AUDIT.md) | Security strengths, findings and fixes |
| [IMPLEMENTATION_ROADMAP.md](IMPLEMENTATION_ROADMAP.md) | The work in phases, each task with its changes, tests and acceptance |

## How this was checked

- The code was read for each area: `internal/billing` (8,700 lines), `internal/auth`, `internal/tickets`, `internal/jobs`,
  `internal/webhooks`, `internal/plugins`, `internal/nodes`, the 115 migrations and `api/openapi.yaml` (460 paths).
- Every endpoint named in the inventory was checked against `api/openapi.yaml` by script.
- `go test ./...` passed on this commit (2026-12-27). It includes 40 billing unit tests.
- Earlier, on 2026-12-22, people walked through the panel as a customer, reseller, provider and superadmin
  (docs/plan/TODO-whmcs-parity.md, section C).

Not done for this audit:

- The billing end-to-end suite (test/e2e/install/billing.py) was not re-run.
- No live Stripe, PayPal or Namecheap account was used. Those are tested against fakes only.
- No phone or tablet test, and no load test.

## Status words

| Status | Meaning here |
|---|---|
| IMPLEMENTED | The code path was read end to end and an automated test covers it |
| PARTIALLY IMPLEMENTED | Works, but an important part of the feature is missing |
| UI ONLY / BACKEND ONLY | One side exists without the other (none found) |
| NOT IMPLEMENTED | No meaningful code |
| BROKEN | Exists and does the wrong thing |
| NEEDS VERIFICATION | Not enough evidence either way |

Priority: **P0** blocks running a hosting business, **P1** is expected by most providers, **P2** is nice to have.
