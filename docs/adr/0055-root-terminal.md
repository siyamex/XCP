# ADR-0055: Root terminal behind a fresh password and second factor

- Status: accepted
- Date: 2026-11-30
- Feature: ADM-SRV-10 (web terminal as root, 2FA re-check required); builds
  on ADR-0042 (web terminal)

## Context

Admins want a root shell in the browser, as other panels give. A root shell
is the whole server. If someone else gets hold of an admin's browser
session, for example through a stolen cookie or an unlocked laptop, they
must not get root with it.

## Decision

- **Its own units.** `xcp-term-root.socket` listens on
  `/run/xcp-userd/root.term`. Like the account terminals' sockets
  (ADR-0042), only root and the `xcp` group can reach it.
  `xcp-term-root.service` runs `xcp-userd --terminal --root --home /root`
  as root.
- **xcp-userd and root.** xcp-userd still refuses to run as root, except
  with `--root`. `--root` works only together with `--terminal` and only
  as root.
- **Starting.** The agent starts the socket (`UserHelperStart` with
  `root`) the first time it is needed.
- **Fresh confirmation every time.** `POST /server/terminal/unlock` takes
  the password and a current authenticator code (or a recovery code). It
  has the login's rate limits and refuses a code that was already used.
  Success allows this session one root terminal within 5 minutes; opening
  the terminal uses the permission up. The permission lives only in
  xcp-api's memory, so a restart drops it.
- **Who.** Admins only, and not while impersonating. API tokens cannot do
  it, and the WebSocket needs the panel's own origin. Logins without
  two-factor sign-in cannot open it, so admins who want it must set up
  two-factor sign-in first. Logins with only passkeys can still confirm
  with a recovery code, which uses that code up.
- **While open.** The terminal follows the same rules as the account
  terminals:
  - it closes after 30 minutes idle;
  - every minute the panel checks that the session is still alive and the
    login is still an admin;
  - `terminal.root_open` and `terminal.root_close` go to the audit log.
  
  What is typed and shown is not recorded.

## Consequences

- A stolen session alone cannot open a root shell. The attacker also
  needs the password and the second factor, within 5 minutes.
- An admin with only passkeys uses up a recovery code for each root
  terminal. Confirming with a passkey (WebAuthn) can come later.
- Root's shell runs outside every account slice, so no limits apply to it.
