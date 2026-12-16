# ADR-0123: FOSSBilling server manager

- Status: accepted
- Date: 2026-12-16
- Feature: ADM-DEV-05 (billing integrations), after the WHMCS module (ADR-0112)

## Decision

A server manager for FOSSBilling, `integrations/fossbilling/library/Server/Manager/Xcp.php` (`Server_Manager_Xcp extends Server_Manager`), talks
to the panel's public API with an admin's or reseller's write token, as the WHMCS module does: accounts are made, suspended, unsuspended,
terminated, given a new password, package or user name by the same endpoints; nothing needs to be installed on the panel. The token is the server's
access hash (or password); a plan's name (or its `xcp_package` custom value) is matched to an XCP package. Changing an account's domain or address
is refused with a reason (the panel does these in its own pages). Failures are `Server_Exception`s with the panel's message. Creating an account that
exists, suspending one that is suspended, cancelling one that is gone are not errors.

## What was and was not checked

The interface (13 abstract methods, the config keys of the constructor, the getters of account and package) was read from FOSSBilling's published
source; the adapter was loaded under a stand-in of it in which PHP checks the method signatures, and run against the real XCP API
(`fossbilling.py`: connection test with a good, a wrong and no token and an unreachable panel, create with a package by plan name and custom value, the
state the panel ends in, password, package, suspend, unsuspend, cancel). It was **not run in FOSSBilling**: its form for a server's fields, the
`Server_Client::getEmail()` getter and its error handling are as read, not tried.

## Addendum (found by the first live run)

The first run of `fossbilling.py` against a live panel (the install run in a container) failed everywhere with "XCP answered 400": the module chose `http` unless *Secure* was
ticked, but the panel only speaks HTTPS, so Go answered a plain request on a TLS port with 400. The module now always uses `https`; *Secure* only decides whether the
certificate is checked (leave it unticked for a self-signed one). The test harness also now gives the plan's custom parameter to the account's package, as FOSSBilling does.
The module was still only run under a stand-in of FOSSBilling's classes, never inside a real FOSSBilling.
