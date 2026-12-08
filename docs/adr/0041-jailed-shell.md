# ADR-0041: The jailed shell

Status: accepted (2026-11-18)

## Context

ADM-ACC-10: a package gives an account no shell, a jailed shell or a full
shell. "Jailed" ran plain bash until now. A jailed user should see their own
files and the tools they need, not the other accounts, their processes or
the server's configuration.

## Options

- `ChrootDirectory` in sshd with a prepared root per account: needs bind
  mounts kept up for every account, covers SSH only, and SFTP needs a
  different setup from commands.
- A setuid helper: a root program the account starts, which is exactly the
  kind of code that must not have bugs.
- **bubblewrap** (`bwrap`, used by Flatpak): an unprivileged program that
  builds a sandbox from Linux namespaces for one process tree. Chosen.

## Decision

- xcp-install installs `bubblewrap` and writes `/usr/sbin/xcp-jailsh`
  (root, 0755). The agent sets it as the login shell of accounts whose
  package says "jailed".
- The shell runs `bwrap` with: `/usr` read-only (and the merged-usr links
  `/bin`, `/lib`, ...), a small `/etc` of read-only files programs need
  (profile, bash, TLS certificates, resolver, time zone, PHP and MariaDB
  client settings, editors), an `/etc/passwd` and `/etc/group` made for the
  session (root, the account, nobody), the home read-write, its own `/tmp`,
  `/var/tmp`, `/run` (with MariaDB's socket), `/dev` and `/proc`, and new
  PID, IPC and UTS namespaces. The network is shared: git, composer and
  curl must work.
- sshd starts the login shell for an interactive session and with `-c` for
  commands, which is also how scp, rsync and the SFTP server
  (`/usr/lib/openssh/sftp-server`, under `/usr`) are started: all of them
  are in the jail.
- It uses `exec`: if bubblewrap is missing or cannot make the sandbox, the
  session ends with an error. There is no fallback to an unjailed shell.

## Consequences

- bubblewrap needs unprivileged user namespaces. Ubuntu allows them for
  bwrap through its AppArmor profile; a container without them (some CI)
  cannot run the jail, and the e2e test says so instead of failing.
- The account's cron jobs (xcp-cronrun) and its websites' PHP are not run
  in this jail; PHP keeps its open_basedir and runs as the account.
- A user can still run every program in `/usr` as themselves, as with a
  full shell; the jail limits what they see, not what they may run.

## Not done

- A web terminal in the same jail.
- Jailing cron jobs (done: ADR-0095).
