# XCP server manager for FOSSBilling

Provisions XCP accounts from FOSSBilling orders: create, suspend, unsuspend, cancel, change password, change package and change user name.
Details and limits: `docs/adr/0123-fossbilling-module.md`.

1. Copy `library/Server/Manager/Xcp.php` to `<fossbilling>/library/Server/Manager/Xcp.php`.
2. In XCP, as an admin or reseller, make an API token with scope **write** (My account, API tokens).
3. In FOSSBilling, System > Hosting servers > New server: manager **XCP**, the panel's host name, port `2443`, tick *Secure* only to have its certificate checked
   (leave it off for a self-signed certificate; the panel is always reached over HTTPS), and put the token in **Access hash** (or **Password**). *Test connection* checks it.
4. In a hosting plan, the plan's name is matched to an XCP package (by name or id); to use another name, set the custom parameter `xcp_package`.

**Not run against a real FOSSBilling.** It was written to the `Server_Manager` interface as published and tested against a stand-in
of it (`test/e2e/install/fossbilling.py`). Try it on a test installation first, and tell us what differs.
