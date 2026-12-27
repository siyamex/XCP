# Architecture audit

## How XCP is built

| Part | What it is |
|---|---|
| `xcp-api` | The web API and the jobs worker, written in Go 1.26. Unprivileged. Serves the React app built into the binary (`web/dist`) |
| `xcp-agent` | Runs as root. Does everything that touches the system (users, Apache, Nginx, PHP-FPM, mail, DNS, FTP) over gRPC (`proto/xcp/agent/v1`). Runs only allow-listed programs (`internal/execx`) |
| Other binaries | `xcp-logd` (logs, traffic, brute force), `xcp-userd`, `xcp-ftpauth`, `xcp-mailauth`, `xcp-mailpolicy`, `xcp-cronrun`, `xcpctl`, `xcp-install` |
| Database | SQLite with STRICT tables, 115 numbered migrations, one writer connection and a read pool (`internal/store`) |
| Jobs | A queue in the same database: leases, lock keys, unique jobs, retries, cron-style schedules (`internal/jobs`) |
| Several servers | "Nodes": more XCP servers reached over mutual TLS (`internal/nodes`); an account can live on one |
| Web | React 19, TypeScript, Vite, Tailwind; types generated from `api/openapi.yaml` (460 paths) |
| Decisions | 201 ADRs in `docs/adr`, one per feature or change |
| Tests | Unit tests per package. About 130 end-to-end suites run against a real install in Docker in CI (`test/e2e/install`) |

Size: about 155,000 lines of Go (without tests) in 91 internal packages, and 48,000 lines of TypeScript.

## Strengths worth keeping

- **Agent split:** the root boundary is narrow and explicit. Config text is always rendered by the agent from validated fields, never sent
  by callers (ADR-0004).
- **Transactions around money:** paying, refunding and provisioning each change the order, the audit log and the job queue in one
  transaction.
- **Jobs:** idempotent by design (lock keys, unique jobs, permanent and temporary errors told apart).
- **Real end-to-end tests:** suites install the panel in a container and use it as a customer would.
- **Decision records:** every behaviour can be traced to an ADR.

## Weak spots for a WHMCS-level product

### W1. A customer is a hosting account

`logins.account_id` points to one account, and `subscriptions` has `account_id` as its primary key. Everything in billing hangs off the
account: the billing profile, credit, add-ons and invoices. So:

- one person with two websites has two logins, two credit balances and two profiles;
- a domain-only customer, or a customer with no hosting yet, cannot exist;
- contacts, customer groups and a customer-level history have nowhere to live.

**Recommendation:** add a `clients` table (profile, credit, contacts, group). Give `accounts`, `subscriptions`, `domain_registrations`,
`orders` and `credit_ledger` a `client_id`. Migrate each existing account to a client of its own, so nothing changes for existing
customers. Keep `subscriptions` per service with its own id. This is the largest change in the roadmap, and most other CRM and checkout
items depend on it.

### W2. Payments are columns on the invoice

`orders.method`, `paid_at`, `payment_intent` and `refunded_at` hold one payment and one full refund. So there is no partial payment, no
partial refund, no record of failed attempts, and nothing to reconcile against the gateways. The reports compute money from mutable
invoice rows, which is why refunds rewrite past months (BROKEN_FUNCTIONALITY.md B3).

**Recommendation:** an insert-only `transactions` table (invoice, kind payment, refund or chargeback, gateway, gateway reference,
amount, currency, fee, time, raw event id). Make the invoice's paid state follow the sum of its transactions. Base reports on
transactions.

### W3. Gateways and registrars are code inside the billing package

Stripe, PayPal and bank transfer are written into `internal/billing` (8,700 lines in one package). The `Registrar` interface also lives
there, with one module. Adding a gateway means changing the billing engine. Plugins (`internal/plugins`) are static pages in a sandboxed
frame and cannot run server code.

**Recommendation:**

- Go interfaces in their own packages: `gateway` (checkout, capture, refund, verify webhook), `registrar` (register, transfer, renew,
  nameservers, lock, EPP code, sync) and `provisioner`.
- Registration of modules at start-up, and module settings stored sealed.
- Move Stripe, PayPal and Namecheap behind them unchanged.
- Server-side plugins (a separate process speaking a small RPC) only if third parties must add modules without a rebuild.

### W4. Provisioning targets only XCP

Paid orders call `accounts.Create`, which talks to this server's agent; store orders never go to a node. A `provisioner` interface with
an XCP implementation would allow node placement rules first, and other panels or VPS platforms later. Driving cPanel, DirectAdmin or
Plesk is a product decision: it turns XCP from a panel into a billing system for other panels.

### W5. Billing email is outside the template system

Account notices use `notice_templates` with variables. Every billing email is a fixed English string in Go, sent inline, and dropped on
failure (BROKEN_FUNCTIONALITY.md B8). Moving them to templates sent through the job queue fixes language, branding, retries and the
missing send log in one change.

### W6. The daily run is one long job per store

`renewalsFor` raises invoices, suspends, reminds and terminates in one pass. Errors that are not conflicts stop the pass (B11). Splitting
it into a job per action and per account would isolate failures, and makes "job failure notifications" a matter of alerting on failed
jobs.

### W7. Scale

SQLite with a single writer is right for one panel on one server and its nodes. It is not built for thousands of concurrent billing
writes, but a hosting business's billing volume (invoices per day, webhook events) is far below SQLite's limits. Re-evaluate only if XCP
is meant to bill for many separate panels.

## Technical debt seen

- `internal/billing/service.go` and `renewals.go` hold unrelated concerns (store, subscriptions, refunds, reports, page text). Split them
  when W2 and W3 are done, not before.
- Two `orders` table rebuilds (migrations 0097 and 0102) and many added columns show the invoice table carrying more and more kinds. W2 is the place to
  stop that.
