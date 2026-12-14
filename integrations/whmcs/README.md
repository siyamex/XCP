# XCP server module for WHMCS

Provisions XCP accounts from WHMCS orders: create, suspend, unsuspend, terminate, change password, change package.
Details and limits: `docs/adr/0112-whmcs-module.md`.

1. Copy `modules/servers/xcp/` to `<whmcs>/modules/servers/xcp/`.
2. In XCP, as an admin or reseller, make an API token with scope **write** (My account, API tokens).
3. In WHMCS, Setup > Products/Services > Servers > Add New Server: module **XCP**, hostname of the panel,
   port `2443`, tick *Secure*, and put the token in **Password**. *Test Connection* checks it.
4. In a product's Module Settings choose **XCP** and put the name (or id) of an XCP package in *Package*.

The service's user name, domain and password are the XCP account's. A WHMCS order for a domain the panel
already hosts, or a user name that is taken, fails with the panel's own message.
