# ADR-0242: Metrics per account, of the mail queue and of certificates

- Status: accepted
- Date: 2026-12-29
- Feature: ADM-SVC-09 (the series ADR-0067 left out)

## Decision

- **Per account**, read from the account's slice at each scrape with the agent call of ADR-0073:
  - `xcp_account_cpu_seconds_total`, a counter for `rate()`;
  - `xcp_account_memory_bytes`, and `xcp_account_memory_limit_bytes` when there is a limit;
  - `xcp_account_processes`;
  - `xcp_account_limit_hits_total{limit}` for `memory`, `processes` and `out_of_memory`.
  - A counter starts again at zero when the slice is made anew, which Prometheus handles. A value the kernel
    does not report has no series.
- **`xcp_mail_queue_messages`** counts up to 500, the most the agent lists. There is no series without a mail
  server.
- **`xcp_certificate_expiry_timestamp_seconds{domain}`** comes from the panel's database, so it is there when the
  agent is down. An empty domain is the server's own certificate. An alert for two weeks is
  `xcp_certificate_expiry_timestamp_seconds - time() < 14 * 86400`.
- The Grafana dashboard gets five panels for them.

## Consequences

- A server with many accounts gets up to seven more series for each account, and one for each certificate.
- Accounts on nodes have no use series here: the agent that is asked is this server's.
