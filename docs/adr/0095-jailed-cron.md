# ADR-0095: Cron jobs run in the account's jail

- Status: accepted
- Date: 2026-12-08
- Feature: docs/plan/06 §1 (jail, P3: SSH, cron and the terminal run through a sandbox)
- Amends: ADR-0041 ("Not done: jailing cron jobs")

## Decision

- `xcp-cronrun` runs a job's command with the account's own login shell when it
  is the jail (`/usr/sbin/xcp-jailsh`, which an account gets when its package
  says "jailed"), as `xcp-jailsh -c <command>`; otherwise with `/bin/sh -c`, as
  before. The shell is read from `/etc/passwd` for the user the job runs as, so
  the package's setting is followed, including after it is changed, with no new
  switch.
- The sandbox is exactly the SSH session's (ADR-0041): the home read-write, `/usr`
  read-only, a short `/etc` and `/etc/passwd`, no other homes or processes, its own
  `/tmp`. If bubblewrap cannot make the sandbox the job fails with its error, as an
  SSH session ends; there is no fallback to an unjailed run.
- Everything else about a run is the same: a unit of its own in the account's
  slice, a time limit, no overlap, the output kept and mailed. The mail is sent by
  `xcp-cronrun` after the job ends, outside the jail.

## Consequences

- A job of a jailed account cannot read other accounts' files or the server's
  configuration, and cannot see them in `ps`; a job that needs something under
  `/etc` that the jail leaves out fails until the admin gives the account a full shell.
- Not done: jailing PHP-FPM beyond `open_basedir` and a private temp folder.
