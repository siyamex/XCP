# ADR-0267: A .htaccess reaches the PHP of its own account only

Status: accepted (2026-12-31)

## Context

Apache connects to every PHP-FPM socket as `www-data`, and customers may write
`SetHandler` and `RewriteRule [H=]` in `.htaccess`. So a customer could name
another account's socket. With `SetEnv PHP_ADMIN_VALUE` the other pool's
`open_basedir` was lifted, and the customer's script ran as the other account.
The pool that PHP's package brings runs as `www-data` without `open_basedir`:
it could read every site.

## Decision

- Every virtual host tells mod_proxy_fcgi, as the last step before PHP, to
  remove `PHP_VALUE` and `PHP_ADMIN_VALUE`, and to pass only a script inside
  the account's own home folder. Another pool refuses that script by its own
  `open_basedir`.
- `AllowOverride FileInfo` becomes `AllowOverrideList` with the same
  directives except mod_proxy_fcgi's, because `ProxyFCGISetEnvIf` in a
  `.htaccess` runs after the virtual host's. `SetHandler`, `AddHandler` and
  rewrite rules stay.
- `xcp_default.conf` in each PHP version's `pool.d` gives the package's `www`
  pool a socket only root can open, and the user nobody. The installer writes
  it for every version, and so does installing a PHP version from the panel:
  the packages of one version can bring another.

## Consequences

- `ProxyFCGISetEnvIf` and `ProxyFCGIBackendType` in a `.htaccess` give error
  500. A module an admin adds to Apache needs its FileInfo directives added to
  `HtaccessList` before customers can use them.
- `PHP_VALUE` and `PHP_ADMIN_VALUE` as environment variables do nothing. PHP
  settings go through the panel or `.user.ini`.
- A site that used the `www` pool by hand stops working; the panel never did.
- PHP under a folder that repeats the home folder's path below a name with a
  dot (`/home/a/public_html/old.bak/home/a/x.php`) is refused.
- Sites are written again after the upgrade (`RenderVersion` 5).
