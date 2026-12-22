# ADR-0168: AlmaLinux and Rocky Linux 9, stage 2 (mail, DNS, FTP)

- Status: accepted
- Date: 2026-12-22
- Feature: P2, "Debian and AlmaLinux drivers" (follows ADR-0167)

## Context

Stage 1 (ADR-0167) refused mail, DNS and FTP on the RHEL family. Three problems stood in the way beyond paths:

- **Postfix 3.5**: RHEL 9 ships it. The agent's main.cf sets `compatibility_level = 3.6` and `smtpd_tls_protocols = >=TLSv1.2`, which 3.5
  does not know.
- **Dovecot without Argon2**: CentOS Stream 9's `dovecot.spec` builds Dovecot 2.3.16 without libsodium, so it has no `ARGON2ID` scheme. The
  agent stores mailbox passwords as `{ARGON2ID}` in its passwd-file. Re-hashing every password into a weaker scheme only for these systems is
  not acceptable.
- **No packaged Radicale 3**: EPEL 9 has no Radicale 3 package that we could confirm. The `radicale` package page lists EPEL 7 only, and no
  `radicale3` package page was found.

## Decision

As in stage 1, the installer gives these systems the layout the agent already uses.

### Mail

- **Postfix**: the agent writes `compatibility_level = 2` and `!SSLv2, !SSLv3, !TLSv1, !TLSv1.1` on the RHEL family (`osinfo.RHEL`). This is
  the same protocol floor in 3.5's syntax.
- **Dovecot**: it signs mailboxes in through `xcp-mailauth`, a new checkpassword program.
  - It reads the login and password from fd 3 and checks them against the agent's passwd-file (Argon2id, in Go) and its sign-on tokens
    (SHA-256, constant-time).
  - `nologin` mailboxes are refused, and an unknown address costs a dummy hash.
  - On success it runs Dovecot's reply program with `USER` set. A file it cannot read is a temporary failure (111), not a wrong password.
  - The userdb stays the passwd-file. On Debian nothing changes.
- **Rspamd** comes from its own repository (`rspamd.com/rpm-stable/centos-9`). Redis comes from AppStream, and `redis-server.service` is
  linked to `redis.service`.
- **Roundcube's PHP extensions** come from Remi (intl, pdo, mbstring, xml).
- **Radicale** comes from the repositories if they have `radicale3`. Otherwise a pinned `radicale==3.2.3` is installed from PyPI into
  `/usr/local/lib/xcp-radicale`, with the `radicale` user and a unit like Debian's. XCP's auth module still loads through `PYTHONPATH`.

### DNS

- PowerDNS comes from EPEL (`pdns`, `pdns-backend-sqlite`).
- `/etc/pdns/pdns.conf` is replaced by a short file that drops to `pdns` and includes `/etc/powerdns/pdns.d`, where XCP's file lives.
- The installer makes `/var/lib/powerdns` and gives it to `pdns`.
- The SQLite schema is read from EPEL's documentation folder. The package is installed with `tsflags=` because minimal images leave out
  documentation.

### FTP

- Pure-FTPd comes from EPEL. XCP's own unit and configuration replace the package's, as on Debian, so the package's unit is stopped.

### What is still refused

- `--mailing-lists`: Mailman 3 is not packaged for EL9.
- `--dns-driver bind`: the BIND driver's paths are not yet mapped.

SELinux enforcing is still refused (ADR-0167).

## Not done

- Nginx in front, PostgreSQL, ClamAV, Node.js and Python apps, the WAF, and PHP extension switching.
- More PHP versions than 8.3.
- Mailman, BIND, an SELinux policy, and AlmaLinux 8.

## Verification

- Unit tests:
  - `xcp-mailauth`'s check: right and wrong passwords, a token, `nologin`, an unknown address, and a missing file;
  - the RHEL Dovecot configuration (checkpassword, no `ARGON2ID` passdb);
  - main.cf for Postfix 3.5;
  - the flags still refused.
- `test/e2e/install/alma.sh` now:
  - checks that `--mailing-lists` is refused;
  - runs a full install and checks that the mail, DNS and FTP services run;
  - runs the websites, DNS, databases, mail, FTP and CalDAV suites, then a second install.

  It is written but not yet run.
- Not verified on a real system:
  - that the EPEL schema path and the Rspamd package's `_rspamd` user are as assumed;
  - that RHEL's Postfix compiled-in daemon paths work with XCP's main.cf, which replaces the package's.
