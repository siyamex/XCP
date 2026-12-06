# ADR-0067: Prometheus metrics and a Grafana dashboard

- Status: accepted
- Date: 2026-12-06
- Feature: ADM-SVC-09 (Prometheus metrics endpoint and Grafana dashboard JSON)

## Context

Admins who run Prometheus and Grafana want the server's state there,
beside their other servers, with their own alert rules.

## Decision

- **One endpoint**, `GET /api/v1/server/metrics`, admins only, in the
  Prometheus text format 0.0.4. It is a normal API route, so the panel's
  sign-in rules apply to it. Prometheus uses a **read-only API token**
  (My account → API tokens) as its bearer token. No new kind of
  credential and no extra port.
- **What it reports:**
  - `xcp_agent_up`: whether the agent answers.
  - The host: uptime, CPU cores and use, load, memory, swap, file systems
    with inodes, network bytes (counters since boot), and each account's
    disk use.
  - `xcp_service_up{service}` for the installed services. A service that
    is not installed has no series, so it cannot raise a false alert.
  - `xcp_jobs_active{status}` (queued and running now) and
    `xcp_jobs_recent{status}` (ended in the last 24 hours; gauges, not
    counters).
  - `xcp_accounts{status}` and `xcp_build_info{version}`.
  - Not processes: their PIDs would make the series pile up.
- **A scrape always gets an answer.** When the agent does not answer
  within 5 seconds, the reply still comes with `xcp_agent_up 0` and the
  families from the panel's database. A failing target would hide the
  one thing an alert should say.
- **Cost.** A scrape asks the agent about the host and about each
  service. The text is kept for 10 seconds, so a faster scrape interval
  costs nothing more; scrape every 15 s or slower. A token's "last used"
  is written at most once a minute.
- **Grafana.** `docs/grafana/xcp-dashboard.json` imports into Grafana 10
  or later, and asks for a Prometheus data source when imported. A test
  makes sure each query uses only metrics the exporter emits.

## Prometheus configuration

The panel's certificate is its own, so give Prometheus the file:

```yaml
scrape_configs:
  - job_name: xcp
    scrape_interval: 30s
    scheme: https
    metrics_path: /api/v1/server/metrics
    authorization: { credentials: "<the token's secret>" }
    tls_config: { ca_file: /etc/xcp/ssl/panel.crt, server_name: <the panel's host name> }
    static_configs: [{ targets: ["<the panel's host name>:2443"] }]
```

## Consequences

- A login that has to set up two-factor sign-in and has not yet gets its
  tokens refused (as for the rest of the API). Scrapes fail until it has.
- Alert rules are the admin's. Sensible ones: `xcp_agent_up == 0`,
  `xcp_service_up == 0`, a file system above 90 %, `xcp_jobs_recent{status="failed"}`.
- Not done: per-account CPU and memory (needs reading the cgroups per
  scrape), mail queue and certificate expiry series.
