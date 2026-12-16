<div align="center">

<img src="docs/images/logo.svg" alt="XCP — XControl Panel" width="360">

### An open-source web hosting control panel, written in Go

Admin, reseller and customer panels in one secure, fast, self-hosted package:
websites, email, DNS, databases, files, SSL and backups — managed from the browser or the API.

[![CI](https://github.com/siyamex/XCP/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/siyamex/XCP/actions/workflows/ci.yml)
[![License: AGPL v3](https://img.shields.io/badge/license-AGPL--3.0-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![React](https://img.shields.io/badge/React-19-61DAFB?logo=react&logoColor=black)](web/package.json)
[![Tailwind CSS](https://img.shields.io/badge/Tailwind_CSS-4-38BDF8?logo=tailwindcss&logoColor=white)](web/package.json)
<br>
[![Ubuntu 24.04](https://img.shields.io/badge/Ubuntu-24.04_LTS-E95420?logo=ubuntu&logoColor=white)](#-installation)
[![OpenAPI](https://img.shields.io/badge/API-OpenAPI_3.1-6BA539?logo=openapiinitiative&logoColor=white)](api/openapi.yaml)
[![Status](https://img.shields.io/badge/status-pre--release-orange)](docs/plan/STATUS.md)
[![Security policy](https://img.shields.io/badge/security-policy-critical?logo=githubactions&logoColor=white)](SECURITY.md)

[Features](#-features) ·
[Screenshots](#-screenshots) ·
[Architecture](#-architecture) ·
[Security](#-security-model) ·
[Installation](#-installation) ·
[Development](#-development) ·
[Roadmap](#-roadmap)

</div>

---

> [!WARNING]
> **XCP is in active development and not ready for production.** Phases P0 (foundations) and
> P1 (MVP) are complete; P2 (shared hosting ready) is in progress. Try it on a test server,
> and please report what you find.

## ✨ Highlights

<table>
<tr>
<td width="33%" valign="top">

**🔐 Secure by design**<br>
The web panel never runs as root. A small, audited agent does the privileged work behind a
typed gRPC API — callers never send shell commands or config text.

</td>
<td width="33%" valign="top">

**⚡ One binary per role**<br>
Go services with an embedded React UI and SQLite. No PHP stack for the panel itself, no
external database to run, upgrades in place.

</td>
<td width="33%" valign="top">

**🧩 Everything a host needs**<br>
Apache + PHP-FPM, Postfix + Dovecot + Rspamd, PowerDNS, MariaDB, Pure-FTPd, Let's Encrypt,
backups — wired together and kept in sync.

</td>
</tr>
<tr>
<td valign="top">

**👥 Three levels**<br>
Admins run the server, resellers sell their own packages under their own brand, customers
manage their sites — each sees only what is theirs.

</td>
<td valign="top">

**🔌 API first**<br>
Every screen is built on a documented REST API (OpenAPI 3.1, 270+ endpoints) with scoped
API tokens and a built-in API explorer.

</td>
<td valign="top">

**🧪 Tested for real**<br>
Unit tests everywhere, plus 45+ end-to-end suites that install XCP on a real server and
drive it the way customers do.

</td>
</tr>
</table>

## 📸 Screenshots

<p align="center">
  <img src="docs/images/home-user.png" alt="Customer home: tools in colourful sections (Email, Domains and websites, Files…) with search and a general information panel" width="100%">
  <br><sub><b>Home</b> — every tool in colourful sections, with search (<kbd>/</kbd>) and a quick jump to any page (<kbd>Ctrl</kbd>+<kbd>K</kbd>)</sub>
</p>

<table>
<tr>
<td width="50%"><img src="docs/images/home-admin-dark.png" alt="Admin home in dark mode: account manager, server manager and more sections"><p align="center"><sub><b>Admin home</b> — dark mode</sub></p></td>
<td width="25%"><img src="docs/images/search.png" alt="Search for pages: typing finds Forwarders"><p align="center"><sub><b>Search for pages</b></sub></p></td>
<td width="25%"><img src="docs/images/phone.png" alt="The home page on a phone: two tiles per row"><p align="center"><sub><b>On a phone</b></sub></p></td>
</tr>
</table>

<table>
<tr>
<td width="50%"><img src="docs/images/admin-dashboard.png" alt="Admin dashboard: CPU, load, memory, disks, accounts by disk use and busiest processes"><p align="center"><sub><b>Admin dashboard</b> — server health at a glance</sub></p></td>
<td width="50%"><img src="docs/images/admin-accounts.png" alt="Accounts list with search, status filter and bulk move"><p align="center"><sub><b>Accounts</b> — search, filter, bulk actions</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/user-email.png" alt="Customer email page: mailboxes with quotas, webmail and Apple profile links"><p align="center"><sub><b>Email</b> — mailboxes, webmail, filters, spam</sub></p></td>
<td><img src="docs/images/user-domains.png" alt="Customer domains page: domains, addon domains, subdomains, aliases and web settings"><p align="center"><sub><b>Domains</b> — sites, subdomains, aliases, web settings</sub></p></td>
</tr>
<tr>
<td><img src="docs/images/admin-backups.png" alt="Backups page for admins: backup report, schedule and system backups"><p align="center"><sub><b>Backups</b> — report, schedule, off-site copies</sub></p></td>
<td><img src="docs/images/user-files.png" alt="File manager: folders with permissions, owners and actions"><p align="center"><sub><b>File manager</b> — upload, edit, archive, permissions</sub></p></td>
</tr>
</table>

<details>
<summary>More screenshots</summary>
<br>

| Sign in | Disk and traffic |
|:---:|:---:|
| <img src="docs/images/login.png" alt="Sign-in page" width="420"> | <img src="docs/images/admin-usage.png" alt="Disk and traffic per account against package limits" width="420"> |
| **Customer backups** | |
| <img src="docs/images/user-backups.png" alt="Customer backups with partial backups and single-file restore" width="420"> | |

</details>

## 🚀 Features

<details open>
<summary><b>🛠️ For admins</b></summary>
<br>

| Area | What you get |
|---|---|
| 🖥️ **Server** | Live dashboard (CPU, memory, disks, processes), services with automatic restarts, task queue, first-run setup, host name, time zone, network time, DNS resolvers, log rotation, updates, reboot, a root terminal behind password and 2FA |
| 👤 **Accounts** | Create, suspend, terminate, change package, move between owners (bulk), notes and tags, impersonation with audit, starter files for new homes, disk and traffic lists |
| 📦 **Packages** | Feature lists, limits (disk, traffic, CPU, memory, disk I/O, processes, PHP workers, mailboxes, databases…), reseller limits and overselling, IP addresses delegated to resellers |
| 🌐 **Web** | Apache + PHP-FPM per account, optional Nginx in front, server-wide web and PHP-FPM settings, custom Apache directives, status page with top sites, PHP versions, server-wide php.ini per version, MariaDB tuning, `~user` previews |
| ✉️ **Mail** | Postfix, Dovecot, Rspamd with DKIM, ClamAV antivirus, port 25 for the mail server only, per-account send limits, mail queue, holds, deliverability checks |
| 🧭 **DNS** | PowerDNS with default records, zone editor, import/export, checks from the internet |
| 🔒 **SSL** | Let's Encrypt for every domain (wildcards through DNS-01), SSL storage for any domain, TLS profiles, OCSP stapling and default HSTS, uploads, CSRs, self-signed certificates |
| 🛡️ **Security** | Web application firewall (ModSecurity + OWASP CRS) per domain with rule exclusions and its log, nftables firewall with country blocking, brute-force bans, fork-bomb limits, compiler access, 2FA policy, passkeys, audit log with a tamper-evident hash chain, root SSH keys and password |
| 💾 **Backups** | Schedules, retention, copies to a folder, SFTP, FTP/FTPS, S3, Google Drive or Dropbox, restore removed accounts, system backups, report and alerts |
| 🎨 **Branding** | White-label name, colours, logo, favicon, custom CSS, email templates, announcements |

</details>

<details>
<summary><b>🤝 For resellers</b></summary>
<br>

- Own packages, customers and limits set by the admin
- Own branding for themselves and their customers
- Message customers, reset a customer's 2FA, force a new password
- Disk and traffic lists for their accounts, starter files of their own

</details>

<details>
<summary><b>🧑‍💻 For customers</b></summary>
<br>

| Area | What you get |
|---|---|
| 🌐 **Domains** | Addon domains, subdomains, wildcards, aliases, redirects, canonical host, HTTPS only, HSTS, error pages, caching, IP blocks, password-protected folders, PHP settings per domain |
| ✉️ **Email** | Mailboxes with quotas, forwarders, catch-all, autoresponders, spam filter with allow/block lists, **mail filters** (rules builder or raw Sieve), webmail single sign-on, Thunderbird/Outlook autoconfig, Apple profiles, delivery search |
| 🚀 **Apps** | One-click app installer (WordPress first) from reviewed recipes pinned by SHA-256; WordPress manager (updates, maintenance and debug mode, admin password, search and replace, hardening, auto-updates); Node.js and Python (WSGI/ASGI) apps on a domain: npm install or a virtualenv with pip, environment variables, start/stop/restart, logs, restarted after crashes |
| 🚚 **Migration** | Transfer accounts from a cPanel server over SSH; upload or download backups; import cPanel (cpmove) and DirectAdmin backups: domains, files, databases with their users' passwords, mailboxes with their passwords and mail, forwarders and cron, with a log of what did not come over |
| 🗄️ **Databases** | MariaDB databases and users, remote access, phpMyAdmin single sign-on, one-step wizard; PostgreSQL databases and users (opt-in, read-only or full grants); a private Redis per account |
| 📁 **Files** | Web file manager with editor, archives, permissions, trash, search and disk usage; FTP/FTPS logins with FileZilla export |
| ⏰ **Tools** | Cron jobs, SSH keys, an in-browser terminal (jailed), Git deployment with webhooks, Composer and WP-CLI, visitor statistics, PHP error and slow logs |
| 💾 **Backups** | Full or partial backups, download, **restore single files, folders or databases** |
| 🔐 **Account** | TOTP 2FA, passkeys, recovery codes, sessions, API tokens, language, date format and theme, search over everything (Ctrl+K) |

</details>

## 🏗️ Architecture

```mermaid
flowchart LR
    B([🌐 Browser / API client]) -- HTTPS :2443 --> API

    subgraph Panel ["xcp-api · runs as user xcp"]
        API[REST API + embedded React UI]
        DB[(SQLite)]
        Q[Job queue]
        API --- DB
        API --- Q
    end

    Q -- "gRPC over a Unix socket<br>(peer-credential checked)" --> AG

    subgraph Root ["xcp-agent · root, typed operations only"]
        AG[Agent]
    end

    AG --> WEB[Apache + PHP-FPM]
    AG --> MAIL[Postfix · Dovecot · Rspamd]
    AG --> DNS[PowerDNS]
    AG --> SQL[MariaDB]
    AG --> FTP[Pure-FTPd]
    AG --> SYS[nftables · systemd · quotas]
```

| Binary | Role |
|---|---|
| `xcp-api` | The panel: REST API, web UI, sessions, jobs, scheduling. Unprivileged. |
| `xcp-agent` | The only root component. Renders every config itself from typed requests, validates, reloads, rolls back on failure. |
| `xcp-install` | Idempotent installer and upgrader for Ubuntu 24.04. |
| `xcpctl` | Command-line tool: admin accounts, diagnostics, remote API use. |
| `xcp-logd`, `xcp-mailpolicy`, `xcp-ftpauth`, `xcp-cronrun`, `xcp-userd` | Small helpers for traffic accounting, mail limits, FTP auth, cron and per-user operations. |

Design decisions are recorded as [Architecture Decision Records](docs/adr/) (50+ so far).

## 🔐 Security model

- **Privilege separation** — the web-facing panel runs as an unprivileged user; root work goes
  through a narrow gRPC agent that accepts typed requests, never shell or config text.
- **Accounts are isolated** — each account has its own Linux user, PHP-FPM pool, cgroup slice,
  quota, `open_basedir`, and a jailed shell.
- **Safe file handling** — every root file operation goes through a symlink-refusing file API.
- **Strong authentication** — Argon2id, TOTP 2FA, passkeys (WebAuthn), recovery codes, rate limits,
  password re-confirmation for sensitive actions.
- **Accountability** — an append-only audit log with a hash chain the admin can verify.
- **Encrypted secrets** — keys and passwords at rest are sealed with a server master key.

Found a vulnerability? Please follow the [security policy](SECURITY.md).

## 📦 Installation

> [!NOTE]
> Requires a fresh **Ubuntu 24.04 LTS** server with root access. Debian and AlmaLinux are planned.

```sh
make web build                                   # on your machine: builds the binaries into bin/
scp bin/* root@server:/opt/xcp/
ssh root@server /opt/xcp/xcp-install --hostname panel.example.com
```

The installer prints the panel URL and a one-time admin password. Re-running it upgrades the
binaries and keeps your configuration, keys and data. Use `--dry-run` to see what it would
change, and `xcpctl doctor` to check the server.

## 🧑‍🔧 Development

**Requirements:** Go 1.26+ (an older `go` command downloads 1.26 automatically) and Node 22+.

```sh
go build ./...
go test ./...
```

On Linux, `make all` runs lint, tests, and builds the binaries into `bin/`.

### Run the API locally (any OS)

The dev config uses plain HTTP on 127.0.0.1 and an in-memory fake agent, so nothing on your
machine is changed. Data goes to `.dev/` (git-ignored).

```sh
go run ./cmd/xcpctl admin create --config packaging/dev/xcp.toml --username root
go run ./cmd/xcp-api --config packaging/dev/xcp.toml
curl http://127.0.0.1:2443/api/v1/health
```

Then open <http://127.0.0.1:2443> for the web UI (build it first, below). The API is described
in [api/openapi.yaml](api/openapi.yaml) and browsable in the panel under **API**.

To try the store (`/store`) with paid plans and no Stripe keys, run `go run ./test/devtools/fakestripe` and start `xcp-api` with
`XCP_STRIPE_API=http://127.0.0.1:9911`; in **Store and billing** save any `sk_...` key, the secret `whsec_fake` and the panel address. A checkout
then opens a fake Stripe page whose Pay button sends the panel a correctly signed event.

### Web UI

```sh
cd web
npm ci
npm run build      # into web/dist; rebuild xcp-api to embed it
npm run dev        # or: hot-reload dev server on http://localhost:5173 (proxies /api to xcp-api)
npm run gen:api    # after changing api/openapi.yaml
```

### Project layout

```text
cmd/          binaries (xcp-api, xcp-agent, xcp-install, xcpctl, helpers)
internal/     services, agent, store (SQLite + migrations), HTTP API
proto/        the agent's gRPC protocol
api/          OpenAPI description
web/          React + TypeScript + Tailwind UI
test/e2e/     end-to-end suites run against a real install
docs/         plan, status and architecture decision records
```

## 🗺️ Roadmap

| Phase | Scope | Status |
|---|---|---|
| **P0** | Foundations: agent, API, auth, installer, UI shell | ✅ Done |
| **P1** | MVP: accounts, web, mail, DNS, databases, FTP, SSL, backups | ✅ Done |
| **P2** | Shared hosting ready: resellers, branding, API tokens, remote backups, alerts, Git deploy, Nginx in front; still to come: Debian and AlmaLinux | 🚧 Almost done |
| **P3** | Parity push: cPanel/DirectAdmin importers, app installer, WordPress manager, Node.js and Python apps, PostgreSQL, DNSSEC | 🚧 In progress |
| **P4** | Scale and ecosystem: multiple servers, OIDC/SAML, plugins, billing modules | 🗓️ Planned |

Live progress, feature by feature: [docs/plan/STATUS.md](docs/plan/STATUS.md).

## 🤝 Contributing

Issues and pull requests are welcome. Please read the [plan](docs/plan/) and the
[working rules](MASTER_PROMPT.md) first, keep changes covered by tests, and run `go test ./...`
and the web build before opening a PR. Security issues go through the [security policy](SECURITY.md),
not public issues.

## 📄 License

XCP is free software under the [GNU Affero General Public License v3.0](LICENSE).

<div align="center">
<sub>Built with Go, React and a lot of end-to-end tests.</sub>
</div>
