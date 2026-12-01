# ADR-0059: Node.js and Python apps behind Apache

- Status: accepted
- Date: 2026-12-01
- Features: USR-APP-03 (Node.js apps), USR-APP-04 (Python apps, WSGI/ASGI)

## Context

Customers want to run long-running Node.js or Python web apps next to PHP
sites. Each app has to run as the account, within its limits, survive
reboots and crashes, and answer on the customer's domain with the
certificates XCP already manages.

## Decision

- **One app per domain.** An app takes over a domain (an addon domain or a
  subdomain): the domain's virtual host sends every request to the app.
  `/.well-known/acme-challenge/` is still served by Apache, so AutoSSL keeps
  working. HTTPS ends at Apache (or Nginx in front) as for any site.
- **Runtimes** are the server's:
  - Ubuntu's `nodejs` and `npm`.
  - `python3` with `python3-venv`.

  xcp-install installs them. The panel shows their versions. Choosing among
  several versions is left for later.
- **Ports.** The panel gives each app its own port on 127.0.0.1, from 20000
  to 29999. The app reads it from `PORT` (and `HOST=127.0.0.1`).
- **Start commands:**
  - Node.js: `node <entry>`.
  - Python WSGI: `.venv/bin/gunicorn --bind 127.0.0.1:<port> <module:callable>`.
  - Python ASGI: `.venv/bin/uvicorn --host 127.0.0.1 --port <port> <module:callable>`.

  Everything runs in the app's folder below the home.
- **Installing dependencies** is an action that runs as the account, in its
  slice, through `systemd-run`, like Composer (ADR-0056):
  - Node.js: `npm install --omit=dev`.
  - Python: a `.venv` is made and `pip install -r requirements.txt` runs,
    plus gunicorn or uvicorn.

  The command lines are fixed; nothing the customer types goes into them.
- **systemd unit per app**, `xcp-app-<username>-<id>.service`:
  - It runs as the account's user and group, in the account's slice (its
    CPU, memory and I/O limits).
  - Settings: `NoNewPrivileges`, `PrivateTmp`, `ProtectSystem=full`,
    `Restart=on-failure`.
  - Environment variables the customer sets go to a root-only
    `EnvironmentFile` in `/etc/xcp/apps`, which systemd reads before it
    drops privileges.
  - Keys are `[A-Za-z_][A-Za-z0-9_]*`. Values are one line and are written
    quoted and escaped.
- **The agent holds an account's apps as a whole.** The panel sends all of
  them; the agent writes the units, starts the enabled ones, stops the
  others, and removes units of the account it was not sent. A suspended
  account's apps are stopped. Terminating an account removes them.
- **Logs** are the unit's journal; the panel shows the last lines.

## Consequences

- Other local users can reach an app's loopback port; apps that need
  privacy must check requests themselves, as on any shared host.
- Redirects and canonical-host rules of the domain are not applied in
  front of the app: the app answers every path.
- One version of each runtime for the whole server.
- Removing a domain removes its app from the panel. The unit keeps running
  until the account's apps are next applied (any app change, suspension or
  other account job), which removes it.
- Certificate checks are answered from XCP's shared challenge folder, as
  for every site; the app never sees them.
