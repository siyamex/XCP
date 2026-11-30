# ADR-0053: The web server status is for the agent only; XCP owns log rotation

- Status: accepted
- Date: 2026-11-30
- Feature: ADM-WEB-07 (server status page), ADM-WEB-08 (log rotation settings)

## Context

The admins want Apache's numbers (requests, workers) and the busiest sites,
and they want to choose how long logs are kept.

Ubuntu enables mod_status with `ExtendedStatus On` at `/server-status` and
allows any local client to read it. On a shared server, local clients
include every customer's PHP, cron jobs and shell. The extended status
lists other customers' requests: their URLs, which can carry tokens, and
their visitors' addresses.

Logs are rotated by several files: XCP's own (`xcp-sites`, `xcp-pure-ftpd`,
ADR-0012), rsyslog's (which includes `mail.log` but not `mail.err`), and
journald's limits for the panel, the agent and the services.

## Decision

- **Status location.** xcp-install enables mod_status and writes
  `/etc/apache2/xcp/status.conf`, which is root only (0600) and included
  by xcp.conf.
  - It denies `/server-status` to everyone.
  - It serves `/xcp-server-status`, but only to local requests that carry
    a secret header (`X-XCP-Status`). The secret is 128 random bits,
    written once.
  - The secret is a header, not part of the URL, so it is never written
    to an access log.
  - xcp-agent reads the secret from the file, asks for `?auto`, and
    returns the parsed numbers: rates, workers, connections, and the
    scoreboard grouped by state.
- **Top sites.** The busiest sites come from the bandwidth that xcp-logd
  already counts per domain and day (ADR-0012), so nothing new parses
  logs. The page shows the 10 domains with the most web bytes over 1, 7 or
  30 days.
- **Log rotation.**
  - The panel stores the settings for the sites' logs, FTP and mail:
    frequency, copies kept, compression, and a size limit (`maxsize`).
  - For the journal it stores `SystemMaxUse` and `MaxRetentionSec`.
  - The agent writes XCP's logrotate files and a journald drop-in.
    journald restarts only when its limits change.
  - xcp-install writes the logrotate files only when they are missing, so
    a reinstall keeps the admin's choice.
  - The defaults render exactly what was installed before.
- **Mail logs.** These move to XCP's own `xcp-mail` file, which covers
  `mail.log` and `mail.err`. The agent removes those lines from rsyslog's
  logrotate file, because logrotate refuses a log that is named twice.
  This happens only when the admin saves the settings.

## Consequences

- Customers can no longer read the server status. Anything that relied on
  Ubuntu's `/server-status` stops working. That is intended.
- An rsyslog package upgrade could restore its `mail.log` line. Logrotate
  would then report a duplicate and rotate that log with rsyslog's
  settings until the admin saves again. The panel does not detect this
  yet; the e2e test checks the configuration with `logrotate -d`.
- The visitor reports still read at most 31 rotated copies of a site's
  log, whatever the admin keeps.
- HTTP/3 and per-request details (which URL each worker serves) are not
  shown.
