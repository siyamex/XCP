# ADR-0073: Resource use per account

- Status: accepted
- Date: 2026-12-07
- Features: ADM-SVC-06 (resource usage per account), USR-DASH-09 (resource usage graphs)

## Context

Packages already limit an account's CPU, memory, processes and disk
throughput by putting its processes in a systemd slice
(`xcp.slice/xcp-u.slice/xcp-u-<user>.slice`). The kernel counts what the
slice uses, but nobody could see it: a customer whose site was slow could not
tell whether a limit was reached, and an admin could not find the account that
loaded the server.

## Decision

- **Read the kernel's counters, sample them every five minutes.** The agent
  reads each account slice's `cpu.stat` (CPU time and the time the CPU limit
  held it back), memory in use and how often its limit was reached, killed
  processes, processes in use and refused forks, and bytes read and written
  (`io.stat`). One read of a few files per account; nothing runs in the
  account. The panel's scheduler runs a job `resources.sample`, and an admin
  can take a sample at once (`POST /server/resources/sample`).
- **Counters, not gauges, become rates in the panel.** The kernel's counters
  only grow, so the panel keeps the previous values in memory and stores what
  was used in between (CPU milliseconds, bytes, limit hits) with the length of
  the interval. A counter that fell was reset (the slice was made again) and
  its new value is what it gained; a slice not seen at the last sample was made
  since, and counts from zero. The first sample after the panel starts, and one
  after more than 20 minutes without a sample, have no interval: they store the
  gauges (memory, processes) and no rate, so a gap is not drawn as a flat line
  or one huge spike.
- **What a host does not keep is `-1`, never 0.** Ubuntu 24.04 is pure cgroup
  v2 and has all of it. A host with the older layout (CPU in the unified tree,
  memory and processes in trees of their own) has CPU, memory and processes but
  no I/O per account and no throttle or fork-refusal counters; a host with no
  cgroups stores nothing. The page shows only what is measured.
- **Storage.** Table `usage_samples` (account, time, interval, the figures),
  one row per account per sample, removed with the account, pruned after 14
  days: about 4000 rows a day per 14 accounts, a few MB for a busy server. Not
  part of an account's backup: it is the server's history, not the account's
  data.
- **Series for the customer**: hour (5-minute steps), day, and week in 30-minute
  steps (merged, with memory and processes as the most in a step, so a peak is
  not averaged away), with the package's limits for the charts to draw as a
  dashed line, and totals (CPU seconds, peaks, limit hits). Limit hits are the
  moments the memory or process limit was reached or a process was killed for
  memory.
- **Overview for the admin**: every account over the last hour to week, the
  busiest first, with the limit next to the use.
- **Who.** An owner or a sub-user with the stats area, if the feature list has
  `stats`; an admin for any account; the overview and the manual sample are for
  admins only. Another account's owner gets "not found".

## Consequences

- A burst shorter than five minutes shows in the average, not as a spike, and
  a limit hit shows as a mark. Finer sampling would cost more reads and
  storage for little use; the kernel's own counters make the totals exact.
- A restart of the panel loses one interval's rate (the counters are in memory).
- Not done: alerts when an account keeps reaching its limit (the alerts of
  ADR-0059 could use the same figures), per-site CPU (the kernel counts per
  account), and I/O on hosts that use the older cgroup layout.
