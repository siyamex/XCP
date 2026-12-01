# ADR-0057: Nginx in front of Apache, with Apache on the loopback

- Status: accepted
- Date: 2026-12-01
- Feature: ADM-WEB-01 (Nginx and Nginx → Apache drivers): the Nginx →
  Apache part

## Context

Admins ask for Nginx because it handles many connections cheaply and
speaks HTTP/2 well. Our customers' sites rely on Apache: `.htaccess`
rewrites, password-protected folders, and the per-domain options XCP
renders for Apache. A pure Nginx driver would give all of that up and
double every web feature. Running Nginx in front of Apache keeps Apache's
behaviour and adds Nginx where it helps.

## Decision

- **Opt in.** The front is `apache`, the default, or `nginx`. The admin
  switches it in Settings → Web server.
- **Install.** xcp-install installs Nginx switched off, with a temporary
  `policy-rc.d` so that its package does not try to start on Apache's
  port.
- **Apache keeps every vhost as it is.** XCP manages
  `/etc/apache2/ports.conf`:
  - In front mode it is `Listen 127.0.0.1:80` and `127.0.0.1:443`.
  - Back to Apache alone, Ubuntu's own file is put back.
- **The client's address.** `front.conf`, included by xcp.conf, loads
  `mod_remoteip` and trusts `X-Forwarded-For` from 127.0.0.1, so logs,
  the IP blocker and applications see the client's address.
- **Nginx listens on the server's own addresses** (each interface
  address), never on all addresses, which would collide with Apache's
  loopback ports.
  - **Port 80** passes every request to Apache's port 80 with the Host
    header kept.
  - **Port 443** ends TLS with the sites' own certificate files from
    `/etc/xcp/ssl/sites`, chosen by SNI. Names without a certificate get
    the panel's certificate. Nginx then passes the request over TLS to
    Apache's port 443, sending the host name by SNI, so Apache's HTTPS
    vhosts work as before: HSTS, HTTPS-only redirects, `HTTPS=on` for
    applications.
- **One generated file.** The configuration is
  `/etc/nginx/conf.d/xcp-front.conf`, built from the certificate folder
  and the interface addresses. Every site apply or removal writes it
  again if it changed, runs `nginx -t` and reloads Nginx.
- **Switching is checked, with rollback.**
  1. The agent writes the files and runs `apachectl -t` and `nginx -t`.
  2. It restarts Apache on its new ports, then starts Nginx.
  3. If any step fails, the old files come back and Apache restarts on
     them.

## Consequences

- **Dedicated addresses.** Apache sees every connection on 127.0.0.1, so
  a site that is the default site of its dedicated address (ADR-0043)
  answers there by name only. An unknown name on that address gets
  Apache's default site.
- **Double TLS.** HTTPS is encrypted twice: browser to Nginx, then Nginx
  to Apache on the loopback. That costs a little CPU but keeps Apache's
  HTTPS behaviour unchanged.
- **ports.conf.** Ubuntu's file is changed while Nginx is in front. A
  package upgrade that asks about it keeps the local version, because
  installs are non-interactive.
- **Not done.** A pure Nginx driver (Nginx with PHP-FPM, no Apache) and
  serving static files directly from Nginx are not part of this. They
  would need their own renderer for every web feature.
