# ADR-0197: Anonymous FTP

- Status: accepted
- Date: 2026-12-27
- Feature: USR-FTP-04 (P5)

## Context

Some customers want to publish files to anyone with an FTP client, without a password. FTP has no host name in its
protocol, so a server can only tell whose files to show by the address the visitor connected to. Pure-FTPd does this for
anonymous visitors. It uses the home folder of the system user `ftp`, unless `/etc/pure-ftpd/pure-ftpd/<address>` exists, in
which case it uses that.

## Decision

- The admin allows anonymous FTP for the server: `PUT /server/ftp-anonymous`, stored in the setting `ftp.anonymous`. It is
  off by default. Turning it off keeps each account's choice, but the agent gets no addresses, so nothing is served.
- An account turns it on with `PUT /accounts/{id}/ftp/anonymous`. This needs the admin's permission (409 `not_allowed`) and
  an address dedicated to the account (409 `no_address`, ADR-0043). The choice is kept in `ftp_anonymous`, which is part of an
  account's export.
- The account's FTP apply sends `anonymous_ips` with the logins. The agent keeps them in the account's fragment:
  - it makes `public_ftp` in the home if it is missing, owned by the account;
  - it keeps one link per address in `/etc/pure-ftpd/pure-ftpd`, pointing to that account's `public_ftp`, and removes stale
    links, while leaving anything that is not a link alone;
  - it sets `NoAnonymous no` only while there is a link, and restarts Pure-FTPd when the setting changes.

  An address claimed by another account is refused.
- Anonymous visitors can only read: `AnonymousCantUpload yes` and `AnonymousCanCreateDirs no` stay as they are.
- xcp-install creates the system user `ftp`, with an empty home owned by root (`/var/lib/xcp/ftp-anonymous`, 0555), and the
  links folder. An anonymous visitor on any other address gets that empty folder.

## Consequences

- Pure-FTPd follows the link to `public_ftp` as root. A customer can swap `public_ftp` for a link elsewhere. The session then
  runs as the unprivileged `ftp` user and can only read files anyone on the server may read. The customer's own PHP can already
  publish those files, so this adds no access. It does mean such files can be listed over FTP.
- On a server where a user called `ftp` already existed with another home, anonymous visitors on the shared address see that
  home. xcp-install does not change an existing user.
- No uploads (cPanel's "incoming" folder), and no limits on anonymous bandwidth.
- Not covered by an end-to-end script: the container tests have no second address. It was checked on the test server: listing
  and download on the dedicated address, an upload refused, an empty listing on the main address, and the FTP suite passing
  afterwards.
