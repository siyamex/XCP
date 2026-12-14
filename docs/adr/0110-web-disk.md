# ADR-0110: Web Disk (WebDAV)

- Status: accepted
- Date: 2026-12-14
- Feature: USR-FILE-07 (WebDAV access to the home folder, "Web Disk")

## Context

Customers want to open a folder of their hosting like a disk on a computer or phone (Windows, macOS, Linux,
Cyberduck, rclone, mobile apps) without FTP. Apache cannot do it safely: it runs as one user, while each account's files
belong to the account's own user, and the panel already reaches them through a per-account helper that confines every path to the home.

## Decision

- **WebDAV is served by the panel** at `/dav/<login>/…` on the panel's own port, with the library `golang.org/x/net/webdav`
  for the protocol and a file system of our own behind it. That file system is the **file manager's service**: Stat, List,
  Download, Upload and the mkdir, rename and trash operations, sent to the helper that runs as the account's user. The
  limits of the file manager therefore hold unchanged: the home folder is the root, no symbolic link is followed, and files
  are written as the account's user. The WebDAV names are cleaned as rooted paths and joined to the login's folder, so `..`
  cannot climb out of it; links and devices are not listed or opened.
- **Logins of their own.** A customer makes up to ten Web Disk logins (`<account>.<name>`), each with a password (the
  password policy, stored as a salted hash), a folder of the home (must exist; empty is the whole home), a read-only
  switch and an on/off switch. The account's panel password is not used, so a phone can hold a password that reaches one
  folder only. Needs the `webdisk` feature (on in the default list; earlier lists need it added).
- **Basic authentication, no cookie**, outside the API's cookie and CSRF rules (a WebDAV client has neither). The login in
  the address must be the login that signs in. Failures are counted per login (ten, then fifteen minutes) and per address
  (thirty), answering 429 with `Retry-After`, and an unknown login costs the same time as a wrong password. A good check is
  remembered for a minute (a client sends the password with every request and a check is slow by design); a changed
  password, a switch-off or a removal ends it at once, as the remembered check is tied to the stored hash.
- **Closed when the account is**: a suspended or removing account, a login switched off, or a package without the
  feature answer 403. A demo account's logins read only (ADR-0102). A read-only login cannot PUT, MKCOL, DELETE, COPY, MOVE,
  PROPPATCH or LOCK.
- **Writes** are collected in a temporary file (gone when closed) and stored with one upload that replaces the file, so a
  failed upload never leaves half a file; a PUT does not make folders; one upload is at most 8 GiB (the account's disk quota
  still applies). **A delete goes to the trash** of the file manager, and the folder of the login cannot be deleted.
- **One level at a time**: a listing with `Depth: infinity` is refused (403), a missing Depth is one level. Only the
  methods of WebDAV are served. The audit log has what a login does as the file manager's own entries (`files.upload`,
  `files.trash`, ...) with the actor `webdisk:<id>`; passwords are never in it.

## Consequences

- A range request reads from the start (the helper has no ranges), so seeking in a big file costs a read; resuming a download of
  a large file costs the same.
- Locks are kept in memory: a restart of the panel drops them.
- Windows' built-in WebDAV client wants a certificate it trusts and HTTPS on a port it accepts; with the panel's own port it needs
  `\host@SSL@port\DavWWWRoot` or another client; the page says how.
- Not done: Digest authentication, per-login quotas, sharing a folder with a link, CalDAV and CardDAV (USR-MAIL-13), and a
  WebDAV address on a customer's own domain.
