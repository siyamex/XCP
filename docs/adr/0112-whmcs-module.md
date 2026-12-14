# ADR-0112: WHMCS provisioning module

- Status: accepted
- Date: 2026-12-14
- Feature: ADM-DEV-05 (billing system modules), WHMCS first

## Context

Hosting companies sell with a billing system. WHMCS is the common one; it provisions through a "server module", a PHP file
with fixed function names. XCP already has everything such a module needs in its REST API, with API tokens
(ADR-0021): nothing in the panel has to change.

## Decision

- **The module is a client of the public API, shipped in the repository** (`integrations/whmcs/modules/servers/xcp/xcp.php`),
  not code inside the panel. It adds no route and no privilege: whatever a token of an admin or a reseller may do, the module may do, and the
  audit log records it as that login.
- **Connection**: the server's hostname, port and "secure" box in WHMCS give the address; the server's *Password* is an API token
  (scope `write`). `TestConnection` calls `/me` and says whether the token is accepted and belongs to an admin or a reseller.
  Certificates are checked; a self-signed one needs a certificate WHMCS trusts (the module has no switch that turns checking
  off, except `serverinsecure`, which WHMCS never sets and the tests use).
- **Functions**: `CreateAccount` (user name, domain, password and package of the order, the client's email), `SuspendAccount`,
  `UnsuspendAccount`, `TerminateAccount`, `ChangePassword`, `ChangePackage`, `AdminServicesTabFields` (state and package of the
  account on the service page). The product's first option names the XCP package (by name or id).
- **The account is found by its user name** (`GET /accounts?search=` and an exact match), so WHMCS keeps nothing of XCP's
  but the user name it already has. Calls are safe to repeat: suspending a suspended account, unsuspending an active one and
  terminating one that is gone succeed; creating one that exists is refused with the panel's message. Terminating confirms with the
  account's user name, as the API asks.
- **Errors are messages** WHMCS shows in its log: unreachable server, refused token, a read-only token, an unknown package, the
  panel's own validation text.

## Not done

Blesta, HostBill and FOSSBilling modules (each has its own module format; the API is the same, so they are a port), single sign-on
from the WHMCS client area into the panel, usage reporting to WHMCS (`UsageUpdate`), changes of the account's limits other than through its package,
and WHMCS's own product configuration options.

## Consequences

Nothing to run on the server. The module is verified against a real panel by `test/e2e/install/whmcs.py` (PHP CLI loads the file as
WHMCS does and runs the whole life of an account with real tokens), not against a WHMCS installation, which was not available:
WHMCS-side behaviour (parameter names, the `serverinsecure` convention, the Test Connection button) follows its documented
module interface and should be tried once in a real WHMCS.
