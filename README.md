<div align="center">

<img src="docs/images/logo.svg" alt="XCP — XControl Panel" width="340">

### The open-source hosting control panel, built in Go

Admin, reseller and customer panels in one secure, self-hosted package. Websites, email, DNS, databases, files,
SSL, backups, apps, billing and multiple servers, all managed from the browser or the API.

[![CI](https://github.com/siyamex/XCP/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/siyamex/XCP/actions/workflows/ci.yml)
[![License: AGPL v3](https://img.shields.io/badge/license-AGPL--3.0-0ea5e9.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](web/package.json)
[![Tailwind CSS](https://img.shields.io/badge/Tailwind_CSS-4-38BDF8?logo=tailwindcss&logoColor=white)](web/package.json)
[![Ubuntu 24.04](https://img.shields.io/badge/Ubuntu-24.04_LTS-E95420?logo=ubuntu&logoColor=white)](#installation)
[![OpenAPI](https://img.shields.io/badge/API-OpenAPI_3.1-6BA539?logo=openapiinitiative&logoColor=white)](api/openapi.yaml)
[![Status](https://img.shields.io/badge/status-pre--release-f59e0b)](docs/plan/STATUS.md)

**[Features](#features)** · **[Screenshots](#screenshots)** · **[Architecture](#architecture)** · **[Security](#security-model)** ·
**[Installation](#installation)** · **[Development](#development)** · **[Roadmap](#roadmap)**

<br>

<img src="docs/images/home-user.png" alt="The customer home: a navy sidebar with coloured icons, a slim blue welcome bar, and every tool in sections with light, colour-coded icon tiles" width="100%">

</div>

> [!WARNING]
> **XCP is in active development and not yet ready for production.** The foundations and the MVP are complete, and most of the
> shared-hosting, parity and scale features are in. Try it on a test server and please report what you find.

## Why XCP

<table>
<tr>
<td width="33%" valign="top">
<img src="docs/images/icons/secure.svg" width="44" alt=""><br>
<b>Secure by design</b><br>
<sub>The web panel never runs as root. A small agent does the privileged work behind a typed gRPC API: callers never send shell commands or config text.</sub>
</td>
<td width="33%" valign="top">
<img src="docs/images/icons/fast.svg" width="44" alt=""><br>
<b>Light and fast</b><br>
<sub>Go services with an embedded React UI and SQLite. No PHP stack for the panel itself, no external database to run, upgrades in place.</sub>
</td>
<td width="33%" valign="top">
<img src="docs/images/icons/stack.svg" width="44" alt=""><br>
<b>The whole hosting stack</b><br>
<sub>Apache + PHP-FPM, Postfix + Dovecot + Rspamd, PowerDNS, MariaDB, PostgreSQL, Pure-FTPd, Let's Encrypt and backups, wired together and kept in sync.</sub>
</td>
</tr>
<tr>
<td valign="top">
<img src="docs/images/icons/roles.svg" width="44" alt=""><br>
<b>Admins, resellers, customers</b><br>
<sub>Admins run the servers, resellers sell their own packages under their own brand, and customers manage their sites. Each sees only what is theirs.</sub>
</td>
<td valign="top">
<img src="docs/images/icons/api.svg" width="44" alt=""><br>
<b>API first</b><br>
<sub>Every screen is built on a documented REST API (OpenAPI 3.1, 500+ operations, v1 frozen) with scoped tokens, webhooks and a built-in explorer.</sub>
</td>
<td valign="top">
<img src="docs/images/icons/tested.svg" width="44" alt=""><br>
<b>Tested for real</b><br>
<sub>Unit tests everywhere, plus 100+ end-to-end suites that install XCP on a real system and drive it the way customers do.</sub>
</td>
</tr>
</table>

## Screenshots

<table>
<tr>
<td width="50%"><img src="docs/images/home-admin-dark.png" alt="The admin home in dark mode"><p align="center"><sub><b>Admin home</b>, dark mode</sub></p></td>
<td width="25%"><img src="docs/images/search.png" alt="Search for pages: typing 'mail' lists the email tools with their icons"><p align="center"><sub><b>Search anything</b> with <kbd>Ctrl</kbd>+<kbd>K</kbd></sub></p></td>
<td width="25%"><img src="docs/images/phone.png" alt="The home page on a phone"><p align="center"><sub><b>On a phone</b></sub></p></td>
</tr>
</table>

<table>
<tr>
<td width="50%"><img src="docs/images/admin-dashboard.png" alt="Admin overview: CPU, load, memory, uptime, disks, accounts by disk use and busiest processes"><p align="center"><sub><b>Server overview</b>: health at a glance</sub></p></td>
<td width="50%"><img src="docs/images/admin-accounts.png" alt="Accounts list with search and a status filter"><p align="center"><sub><b>Accounts</b>: search, filter, bulk actions</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/user-email.png" alt="Customer email page: mailboxes and forwarders"><p align="center"><sub><b>Email</b>: mailboxes, forwarders, filters, spam</sub></p></td>
<td><img src="docs/images/user-domains.png" alt="Customer domains page: domains, add domain, web settings"><p align="center"><sub><b>Domains</b>: sites, subdomains, aliases, web settings</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/user-apps.png" alt="The app installer: WordPress, Joomla, Grav and more by category"><p align="center"><sub><b>App installer</b>: reviewed recipes, checksum-pinned</sub></p></td>
<td><img src="docs/images/admin-backups.png" alt="Admin backups: report, schedule and system backups"><p align="center"><sub><b>Backups</b>: report, schedule, off-site copies</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/store.png" alt="The public store: hosting plans with prices and a domain search"><p align="center"><sub><b>Public store</b>: plans, domains, renewals</sub></p></td>
<td><img src="docs/images/admin-billing.png" alt="Store and billing: revenue, renewals, Stripe settings"><p align="center"><sub><b>Store and billing</b>: Stripe, receipts, renewals</sub></p></td>
</tr>
</table>

<details>
<summary><b>More screenshots</b></summary>
<br>

| Admin home | Sign in |
|:---:|:---:|
| <img src="docs/images/home-admin.png" alt="The admin home in light mode" width="420"> | <img src="docs/images/login.png" alt="Sign-in page" width="420"> |

</details>

## Features

### <img src="docs/images/icons/server.svg" width="28" align="center" alt=""> For admins

| | Area | What you get |
|:---:|---|---|
| <img src="docs/images/icons/server.svg" width="32" alt=""> | **Server** | Live overview (CPU, memory, disks, processes), services with automatic restarts, task queue, first-run setup, host name, time zone, network time, DNS resolvers, log rotation, updates, reboot, a root terminal behind password and 2FA |
| <img src="docs/images/icons/accounts.svg" width="32" alt=""> | **Accounts** | Create, suspend, terminate, rename, change package, move between owners (bulk), notes and tags, impersonation with audit, starter files, disk and traffic lists |
| <img src="docs/images/icons/packages.svg" width="32" alt=""> | **Packages** | Feature lists and limits (disk, traffic, CPU, memory, I/O, processes, PHP workers, mailboxes, databases…), reseller limits and overselling, delegated IP addresses |
| <img src="docs/images/icons/web.svg" width="32" alt=""> | **Web** | Apache + PHP-FPM per account, optional Nginx in front, PHP versions with per-version php.ini, custom Apache directives, config overrides, status page, `~user` previews |
| <img src="docs/images/icons/mail.svg" width="32" alt=""> | **Mail** | Postfix, Dovecot and Rspamd with DKIM, ClamAV, per-account send limits, mail queue, delivery tracing, mailing lists, calendars and contacts (CalDAV / CardDAV) |
| <img src="docs/images/icons/dns.svg" width="32" alt=""> | **DNS** | PowerDNS with templates, zone editor, DNSSEC, a DNS cluster, external providers (Cloudflare and Route 53), dynamic DNS |
| <img src="docs/images/icons/ssl.svg" width="32" alt=""> | **SSL** | Let's Encrypt for every domain (wildcards through DNS-01), certificate storage, TLS profiles, OCSP stapling, HSTS, uploads, CSRs |
| <img src="docs/images/icons/security.svg" width="32" alt=""> | **Security** | ModSecurity + OWASP CRS per domain, nftables firewall with country blocking, brute-force bans, malware scans, 2FA policy, passkeys, a tamper-evident audit log |
| <img src="docs/images/icons/backups.svg" width="32" alt=""> | **Backups** | Schedules, incremental backups, retention, copies to SFTP, FTP/FTPS, S3, Google Drive or Dropbox, restore removed accounts, system backups, a report with alerts |
| <img src="docs/images/icons/branding.svg" width="32" alt=""> | **Branding** | White-label name, colours, logo, favicon, custom CSS, menu links, email templates, announcements, languages |

### <img src="docs/images/icons/resellers.svg" width="28" align="center" alt=""> For resellers

- Their own packages, customers and limits, within what the admin allows
- Their own branding for themselves and their customers
- Message customers, reset a customer's 2FA, force a new password
- Disk and traffic lists, IP addresses and starter files of their own

### <img src="docs/images/icons/customers.svg" width="28" align="center" alt=""> For customers

| | Area | What you get |
|:---:|---|---|
| <img src="docs/images/icons/domains.svg" width="32" alt=""> | **Domains** | Addon domains, subdomains, wildcards, aliases, redirects, HTTPS only, HSTS, error pages, caching, IP blocks, protected folders, maintenance page, previews, environment variables |
| <img src="docs/images/icons/mail.svg" width="32" alt=""> | **Email** | Mailboxes with quotas, forwarders, autoresponders, spam filter, mail filters (rules or Sieve), webmail single sign-on, mail app setup, delivery search, CSV import |
| <img src="docs/images/icons/apps.svg" width="32" alt=""> | **Apps** | One-click installer (WordPress, Joomla, MediaWiki, Grav, DokuWiki, PrivateBin, FreshRSS, phpMyAdmin, Roundcube) from reviewed, SHA-256-pinned recipes; a WordPress manager; Node.js and Python apps |
| <img src="docs/images/icons/migration.svg" width="32" alt=""> | **Migration** | Transfer from a cPanel server over SSH; import cPanel and DirectAdmin backups with domains, files, databases, mailboxes, forwarders and cron |
| <img src="docs/images/icons/databases.svg" width="32" alt=""> | **Databases** | MariaDB and PostgreSQL databases and users, remote access, phpMyAdmin single sign-on, a one-step wizard, a private Redis |
| <img src="docs/images/icons/files.svg" width="32" alt=""> | **Files** | File manager with editor, archives, permissions, trash and disk usage; Web Disk (WebDAV); FTP/FTPS logins |
| <img src="docs/images/icons/tools.svg" width="32" alt=""> | **Tools** | Cron jobs, SSH keys, an in-browser terminal (jailed), Git deployment, Composer and WP-CLI, visitor statistics, error and slow logs |
| <img src="docs/images/icons/account.svg" width="32" alt=""> | **Account** | TOTP 2FA, passkeys, recovery codes, sessions, API tokens, language, theme, search over everything |

### <img src="docs/images/icons/store.svg" width="28" align="center" alt=""> Business and scale

| | Area | What you get |
|:---:|---|---|
| <img src="docs/images/icons/store.svg" width="32" alt=""> | **Storefront** | A public store with your plans, Stripe Checkout, one account per payment, domain search and sales |
| <img src="docs/images/icons/billing.svg" width="32" alt=""> | **Billing** | Monthly and yearly renewals with a grace period, reminders, numbered receipts with tax, refunds and disputes, a "My plan" page for customers |
| <img src="docs/images/icons/plugins.svg" width="32" alt=""> | **Integrations** | WHMCS and FOSSBilling server modules, MyOwnFreeHost, webhooks, plugins that add pages to the menu |
| <img src="docs/images/icons/nodes.svg" width="32" alt=""> | **Multiple servers** | Place accounts on nodes over mutual TLS, move them between nodes, push settings, and connect nodes behind NAT that dial the panel |
| <img src="docs/images/icons/sso.svg" width="32" alt=""> | **Single sign-on** | OpenID Connect and SAML 2.0 (Entra ID, Okta, Keycloak…), staff logins with areas, team members for customers |

## Architecture

```mermaid
flowchart LR
    B([Browser / API client]) -- HTTPS :443 through Apache, or :2443 --> API

    subgraph Panel ["xcp-api · runs as user xcp"]
        API[REST API + embedded React UI]
        DB[(SQLite)]
        Q[Job queue]
        API --- DB
        API --- Q
    end

    Q -- "gRPC over a Unix socket<br>(peer-credential checked)" --> AG
    Q -- "gRPC over mutual TLS" --> NODE

    subgraph Root ["xcp-agent · root, typed operations only"]
        AG[Agent]
    end

    subgraph Nodes ["Other servers"]
        NODE[xcp-agent on a node]
    end

    AG --> WEB[Apache + PHP-FPM]
    AG --> MAIL[Postfix · Dovecot · Rspamd]
    AG --> DNS[PowerDNS]
    AG --> SQL[MariaDB · PostgreSQL]
    AG --> FTP[Pure-FTPd]
    AG --> SYS[nftables · systemd · quotas]
```

| Binary | Role |
|---|---|
| `xcp-api` | The panel: REST API, web UI, sessions, jobs and scheduling. Unprivileged. |
| `xcp-agent` | The only root component. Renders every config itself from typed requests, validates, reloads and rolls back on failure. |
| `xcp-install` | Idempotent installer and upgrader for Ubuntu 24.04; also sets up nodes. |
| `xcpctl` | Command-line tool: admin accounts, diagnostics, remote API use. |
| `xcp-logd`, `xcp-mailpolicy`, `xcp-ftpauth`, `xcp-cronrun`, `xcp-userd` | Small helpers for traffic accounting, mail limits, FTP sign-in, cron and per-user operations. |

Every design decision is recorded as an [Architecture Decision Record](docs/adr/) (150+ so far).

## Security model

- **Privilege separation.** The web-facing panel runs as an unprivileged user. Root work goes through a narrow gRPC agent that accepts
  typed requests, never shell or config text.
- **Isolated accounts.** Each account has its own Linux user, PHP-FPM pool, cgroup slice, quota, `open_basedir` and a jailed shell.
- **Safe file handling.** Every root file operation goes through a file API that refuses symlinks.
- **Strong sign-in.** Argon2id, TOTP 2FA, passkeys (WebAuthn), recovery codes, rate limits, SSO, and the password asked again for
  sensitive actions.
- **Accountability.** An append-only audit log with a hash chain the admin can verify.
- **Encrypted secrets.** Keys and passwords at rest are sealed with a server master key.

Found a vulnerability? Please follow the [security policy](SECURITY.md).

## Installation

> [!NOTE]
> Requires a fresh **Ubuntu 24.04 LTS** server with root access. Debian and AlmaLinux are planned.

```sh
make web build                                   # on your machine: builds the binaries into bin/
scp bin/* root@server:/opt/xcp/
ssh root@server /opt/xcp/xcp-install --hostname panel.example.com
```

The installer prints the panel URL and a one-time admin password. Re-running it upgrades the binaries and keeps your
configuration, keys and data. Use `--dry-run` to see what it would change, and `xcpctl doctor` to check the server.

## Development

**Requirements:** Go 1.26+ (an older `go` command downloads 1.26 automatically) and Node 22+.

```sh
go build ./...
go test ./...
```

On Linux, `make all` runs lint and tests and builds the binaries into `bin/`.

### Run the panel locally (any OS)

The dev config uses plain HTTP on 127.0.0.1 and an in-memory fake agent, so nothing on your machine is changed. Data goes to
`.dev/` (git-ignored).

```sh
go run ./cmd/xcpctl admin create --config packaging/dev/xcp.toml --username root
go run ./cmd/xcp-api --config packaging/dev/xcp.toml
curl http://127.0.0.1:2443/api/v1/health
```

Then open <http://127.0.0.1:2443> for the web UI (build it first, below). The API is described in
[api/openapi.yaml](api/openapi.yaml) and browsable in the panel under **API**.

To try the store (`/store`) with paid plans and no Stripe keys, run `go run ./test/devtools/fakestripe` and start `xcp-api` with
`XCP_STRIPE_API=http://127.0.0.1:9911`. In **Store and billing**, save any `sk_...` key, the secret `whsec_fake` and the panel
address. A checkout then opens a fake Stripe page whose Pay button sends the panel a correctly signed event.

### Web UI

```sh
cd web
npm ci
npm run build      # into web/dist; rebuild xcp-api to embed it
npm run dev        # or a hot-reload dev server on http://localhost:5173 (proxies /api to xcp-api)
npm run gen:api    # after changing api/openapi.yaml
```

The README's icon tiles are made from the panel's own icons: `node scripts/readme-icons.mjs` (from `web/`).

### Project layout

```text
cmd/            binaries (xcp-api, xcp-agent, xcp-install, xcpctl, helpers)
internal/       services, agent, store (SQLite + migrations), HTTP API
proto/          the agent's gRPC protocol
api/            OpenAPI description and the v1 compatibility baseline
web/            React + TypeScript + Tailwind UI
integrations/   WHMCS and FOSSBilling server modules
marketplace/    Plugins that come with the panel
test/e2e/       end-to-end suites run against a real install
docs/           plan, status and architecture decision records
```

## Roadmap

| Phase | Scope | Status |
|---|---|---|
| **P0** | Foundations: agent, API, auth, installer, UI shell | ✅ Done |
| **P1** | MVP: accounts, web, mail, DNS, databases, FTP, SSL, backups | ✅ Done |
| **P2** | Shared hosting: resellers, branding, API tokens, remote backups, alerts, Git deploy, Nginx in front. Still to come: Debian and AlmaLinux | 🚧 Almost done |
| **P3** | Parity: cPanel/DirectAdmin import, app installer, WordPress manager, Node.js and Python apps, PostgreSQL, DNSSEC | 🚧 Mostly done |
| **P4** | Scale and ecosystem: multiple servers (including nodes behind NAT), OIDC and SAML, plugins, WHMCS and FOSSBilling, a built-in store | 🚧 In progress |

Live progress, feature by feature: [docs/plan/STATUS.md](docs/plan/STATUS.md).

## Contributing

Issues and pull requests are welcome. Please read the [plan](docs/plan/) and the [working rules](MASTER_PROMPT.md) first, keep
changes covered by tests, and run `go test ./...` and the web build before opening a pull request. [CONTRIBUTING.md](CONTRIBUTING.md) has the steps.

The easiest start is a plugin for the marketplace: plain HTML and JavaScript, see the [plugin guide](docs/guides/plugins.md).
A theme for the providers' home page is a stylesheet and a small manifest: see the [theme guide](docs/guides/themes.md).
Payment gateways, registrars and products are modules: see the [module guide](docs/guides/modules.md). Security issues go through the
[security policy](SECURITY.md), not public issues.

## License

XCP is free software under the [GNU Affero General Public License v3.0](LICENSE).

<div align="center">
<br>
<sub>Built with Go, React and a lot of end-to-end tests.</sub>
</div>
