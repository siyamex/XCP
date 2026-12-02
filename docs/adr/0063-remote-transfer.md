# ADR-0063: Transferring accounts from a cPanel server over SSH

- Status: accepted
- Date: 2026-12-02
- Feature: ADM-MIG-04 (remote transfer tool)

## Context

Copying `cpmove` archives by hand for each account is slow. Hosts want to
point XCP at the old server and pick accounts. The import itself is
already solved (ADR-0062). What is missing is getting each archive here.

## Decision

- **Source servers.** The admin adds a server: name, host, port, user
  (root, or a user allowed to run `pkgacct`).
  - Authentication is an ed25519 key that XCP makes, whose public key the
    admin adds to the source's `authorized_keys`, or a password.
  - The private key and password are kept encrypted with the master key.
- **Host keys are pinned at the first test.** Testing a source connects,
  records the host key and shows its SHA-256 fingerprint, for the admin to
  compare with the source's own. Every later connection must present that
  key or it is refused. Forgetting the key, after a reinstall for example,
  is a separate action.
- **cPanel sources.**
  - Testing checks that `/scripts/pkgacct` is there.
  - The accounts are listed from `/var/cpanel/users/*`: user, main domain
    and plan, read from `USER=`, `DNS=` and `PLAN=`.
- **One job per account.**
  1. On the source, `/scripts/pkgacct <user> <dir>` runs into
     `/root/xcp-transfer-<id>`. Names are checked
     (`^[a-z][a-z0-9_-]{0,31}$`) before they go into a command.
  2. The archive is read back with `cat` over SSH and written into the
     import folder, through the agent's chunked upload (ADR-0062,
     ADM-MIG-06).
  3. The folder on the source is removed.
  4. The import starts as if the admin had started it: same username or a
     new one, a package, the account password the admin gives.
- **Transfers are recorded** with their source, account, steps and the
  import they started. The import's own record has the rest.
- **The panel does the SSH work.** The agent only writes the file. Every
  SSH session has a time limit and a size limit on the archive.

## Not done

- **DirectAdmin and XCP sources.** DirectAdmin's command-line backup
  differs between versions. XCP to XCP needs XCP's own backup format here.
- **rsync of large homes** before the final switch. The home comes inside
  the archive.
- **DNS switch helpers.** After a transfer the domains still point at the
  old server. The admin changes the records or nameservers there.
