# ADR-0152: Web traffic of accounts on nodes

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), a "not done" item of ADR-0119 ("usage and statistics from nodes", first part)

## Decision

xcp-logd counts bytes by reading this server's access logs. An account on a node has its logs on the node, so its traffic was never counted (bandwidth limits, the usage list and the
statistics showed nothing). Now, once a minute, a job in xcp-api (`nodes.traffic`) asks each **online** node's agent for what its access logs gained:

- two new agent calls, `WebLogList` (the `*.access.log` file names in `/var/log/apache2/xcp`) and `WebLogRead` (name, inode, offset: the complete lines gained since, at most 2 MiB per
  call so it fits gRPC's default reply limit, cut at a line, with the new offset; the file name must match `[A-Za-z0-9._-]+.access.log`, so no other file can be read). They use the same
  tail logic as xcp-logd (rotation via `path.1`, a truncated file read again from the start);
- the controller adds the lines up with the same parser, keeps its place per node and file in the same `log_offsets` table (`node:<id>:<file>`), and stores the bytes per domain and day like
  xcp-logd does. A domain is counted only if its account **lives on that node**;
- the first time a node is looked at its logs are only marked, not counted (their past is not this panel's business, as for this server); a node that does not answer is noted and
  skipped with its offsets kept, so nothing is lost or counted twice; a node that was away for long is caught up over several rounds (16 chunks per file per round).

## Not done

- **Only web traffic.** Mail and FTP bytes, mail delivery tracking, brute-force detection and the visitor statistics of node accounts are still not collected (they read this server's journal, FTP log and
  panel).
- A rotated log's old part is read only up to one chunk (a very long pause can lose the last lines of the old file).
- Tested with a fake agent (the first look marks, new lines are counted once over several rounds, a line without its newline waits, a domain of an account elsewhere is not counted, a failing node is noted
  and the other counted) and with the real agent code on a temporary folder (chunks of at most 2 MiB that add up to the whole file, other file names refused). Not tried on a real node.

## Addendum: FTP bytes

The same two calls take a `source`: empty for the web access logs, `ftp` for Pure-FTPd's transfer log (`/var/log/pure-ftpd/xferlog`, one file, only that name). The round now counts a
node's FTP transfers for the account of the domain in the login (`user@domain`), with the same offsets, first-look marking and failure handling; a node that does not know the `ftp`
source (an older agent) still has its web traffic counted. Shortcut: the transfer log's times are read in the controller's time zone, so a node in another zone can put a transfer
on the neighbouring day near midnight. Mail bytes, delivery tracking, brute-force detection and visitor statistics of node accounts are still not collected. Unit-tested with the fake agent.
