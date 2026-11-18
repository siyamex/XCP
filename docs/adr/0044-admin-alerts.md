# ADR-0044: Admin alerts come from a five-minute check, open on the second sighting and go to contacts by job

- Status: accepted
- Date: 2026-11-18
- Features: ADM-NOT-01 (contacts), ADM-NOT-02 (alert types)

## Context

The admin learned about problems only by looking at the panel: a stopped
service, a full disk, failing renewals or backups. ADR-0033 tells customers
about their own limits; nothing told the admin. The facts are already there:
the agent's server and service status, the mail queue, the certificates,
backups and bans tables, usage, and the update check.

## Decision

- **One check job** (`alerts.check`, every five minutes, also run from the
  page) runs these checks in turn:
  - **service down:** a service of the service manager that is enabled but
    not running, or an agent that does not answer;
  - **disk full:** space or inodes past the threshold (default 90 %), with
    98 % critical;
  - **high load:** the 5-minute load per core past the threshold (default 2);
  - **mail queue:** at least the threshold of messages waiting (default 200);
  - **certificates not renewed:** automatic certificates closer to expiry
    than the threshold (default 14 days; they are renewed 30 days before);
    critical under 3 days. One alert for all of them.
  - **backup failed:** failed backups or remote copies in the last day;
  - **many bans:** automatic firewall bans in the last hour past the
    threshold (default 20);
  - **account at its limit:** disk space, or traffic this month (one alert
    per account);
  - **update:** a newer XCP release (from the update check).
- **Alerts open on the second sighting in a row** and resolve on the first
  look that no longer finds them. A restart or a short peak pages nobody.
  The sightings are kept in memory, so after a restart an alert takes one
  more look to open. A check that fails (agent away) leaves its alerts as
  they are. When the agent does not answer, that is itself a critical alert,
  and the other service alerts stay open. A kind switched off resolves its
  alerts. Resolved alerts are kept 30 days (`alerts`, migration 0034; one
  open alert per kind and key).
- **Contacts** (`alert_contacts`): each has a channel, the kinds it wants
  (none ticked means all), and an on/off switch. Contacts are told when an
  alert opens, when a warning turns critical and when it resolves; there are
  no reminders. Each message is its own job (5 attempts), so a dead webhook
  never slows the check.
  - **Email** goes through the panel's own SMTP, from the admin email.
  - **Webhook** is a JSON POST, https only, signed with
    `X-XCP-Signature: sha256=<HMAC>` when a secret is set.
  - **Slack** (`hooks.slack.com`), **Discord** (`discord.com/api/webhooks`)
    and **Telegram** (Bot API `sendMessage`) get a text message.
  - The destination is sealed with the panel's secret box. Answers show only
    a hint (the email address, the host of a URL, the Telegram chat), and a
    change with empty destination fields keeps the stored one. Errors leave
    out URLs and the bot token.
- **Test message:** one button queues a test message; its job says what the
  receiver answered.
- Admins only; contact and threshold changes are audited. The dashboard
  shows the number of open alerts.

## Consequences

- At most one message per alert event and contact; a flapping service can
  still cause one pair of messages every ten minutes.
- Messages leave from xcp-api to the addresses admins enter (Slack and
  Discord to their own hosts).
- Not done: reminders for long-open alerts, per-contact quiet hours, alerts
  for resellers, and SMS.
