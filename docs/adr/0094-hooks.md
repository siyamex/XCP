# ADR-0094: Admin hooks and pre-hooks

- Status: accepted
- Date: 2026-12-08
- Feature: docs/plan/08 §5 (admin hooks run from `/etc/xcp/hooks/<event>.d/`; pre-hooks, P3, can stop an action)

## Context

A host that sells accounts wants its own systems told when one is made, held
or removed, and sometimes wants to say no: not to create an account for a
customer who has not paid, not to terminate one with an open invoice. The panel
had the audit log and webhooks to alert contacts, but nothing that could be
asked first.

## Decision

- **Programs in a folder**: `/etc/xcp/hooks/<event>.pre.d/` and `.post.d/`, run
  in name order by `xcp-agent` (so as root, in the agent's own environment:
  its private `/tmp`, a minimal `PATH`, working folder `/`). The admin puts them
  there on the server; the panel only lists them (Settings, Hooks). Nothing
  can be written to that folder from the web.
- **Events**: `account.create`, `account.suspend`, `account.unsuspend`,
  `account.terminate` (by an admin or a reseller, the panel or the API). More
  can be added without changing how hooks work; an unknown event is refused
  by the agent so a request cannot name a folder.
- **Details on standard input**, as JSON: `event`, `phase`, `at`, `actor` (the
  login that did it) and `data` (account id, username, domain, email, owner,
  package, status, and the reason for a suspension; for a creation, the
  requested values). **Never a password.** `XCP_EVENT` and `XCP_PHASE` are in
  the environment.
- **A pre-hook can stop the action**: a program that exits non-zero, does not
  finish within ten seconds or cannot be started stops the later programs and
  the action, which is answered as `409 blocked_by_hook` with the program's
  first line of output as the reason (a line of at most 300 characters,
  without control characters; or "<name> refused it (exit N)" if it said
  nothing). It runs before anything is changed (before the password is hashed
  and before the database is touched); for termination it runs after the
  confirmation is checked, so a typing mistake is not an attempt. The refusal is
  audited (`hook.blocked`, with the hook and the reason). If the agent cannot be
  asked the action fails too: a hook meant to stop something is not skipped
  because it could not be asked.
- **A post-hook cannot stop anything**: after the action has gone through, a
  job runs every program (a minute each at most). A program that fails shows as a
  failed job with its exit code, and nothing is undone.
- **Only what root alone can write is run.** The folder and each program must be
  owned by root and not writable by group or others; a program that is not
  executable, starts with a dot or ends with `~` is ignored (a note, a disabled
  hook, an editor's backup). For a pre-hook, an untrusted folder or program
  **stops the action** with a message saying so, instead of being skipped:
  a bad permission is never a way around a hook that says no. A post-hook that
  is not trusted is not run, and the list says why.
- **Contained**: each program runs in a process group of its own which is killed
  when it ends or times out, so nothing it started stays running; its output is
  kept to 4 KiB; at most 50 programs per folder; the details at most 64 KiB.

## Consequences

- Every create, suspend, unsuspend and terminate costs one local call to the
  agent for the pre-hooks (a folder that does not exist is answered at once).
- The programs run inside the agent's systemd sandbox: files they write to
  `/tmp` or `/var/tmp` are private to it. Use `/var/log`, `/var/lib` or another
  service.
- Not done: hooks for other events (domains, databases, mail), pre-hooks over
  HTTP (a URL the panel asks), a hook that changes what the action does, and
  an editor for the programs in the panel.
