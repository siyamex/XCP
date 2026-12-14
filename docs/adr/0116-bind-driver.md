# ADR-0116: BIND driver for DNS

- Status: accepted
- Date: 2026-12-14
- Feature: the BIND driver of 06-service-drivers.md §5 (zone files, `rndc`, `named-checkzone`)

## Context

XCP serves hosted zones with PowerDNS, through its HTTP API. Some operators run BIND and want to keep doing so. The agent already
reaches DNS through four calls (apply, differ, delete, list) and the panel's database is the source of truth, so a second driver is a
second implementation of those calls.

## Decision

- **`agent.DNSDriver` is the interface** (`Apply`, `Differs`, `Delete`, `List`, `DNSSECKeys`); `agent.DNS` (PowerDNS) and the new `agent.Bind`
  both implement it, and nothing above the agent changes: the zones service, the API and the web are the same.
- **The driver is chosen when the server is installed**: `xcp-install --dns-driver bind` (default powerdns). A server keeps the driver it
  has; asking for the other is refused (the zones are not moved between servers' software). The agent uses BIND when `/etc/bind/xcp-zones.conf`
  exists, which only the installer makes. The `dns` service maps to `named.service` then.
- **What the installer does for BIND**: installs `bind9` and `bind9-utils`; writes `named.conf.options` (an authoritative server: no
  recursion, no zone transfers unless a zone allows them, listening on the loopback and the server's own addresses because
  systemd-resolved holds 127.0.0.53:53); adds one `include "/etc/bind/xcp-zones.conf";` to `named.conf.local` (the admin's own lines
  stay) and creates `/var/lib/bind/xcp`.
- **A zone is a file** `/var/lib/bind/xcp/db.<zone>`, root's and world-readable (it is public data): a header comment with the zone's
  secondaries, the SOA, then the records, one line each, sorted, with the smallest TTL of an RRset for all of it (as the PowerDNS driver does).
  The configuration `xcp-zones.conf` is made from the files that are there (nothing else is stored): a primary zone for each, with
  `notify explicit; also-notify` and `allow-transfer` limited to its secondaries, or `notify no` and no transfers.
- **Nothing BIND would refuse is used.** A new file is written beside the old one, checked with `named-checkzone`, and only then replaces it
  (atomically); the configuration is checked with `named-checkconf` after a change and the old one is put back when BIND refuses it. Then
  `rndc reload <zone>` for a changed zone, or `rndc reconfig` when the list or a zone's transfer settings changed. A zone that has not
  changed is not touched, and `Differs` writes nothing. The serial is date-based (YYYYMMDDnn), kept by XCP, raised only with a change.
- **DNSSEC is not offered with BIND**: a zone with DNSSEC switched on is refused with a message saying so, and the key list is empty.
  (PowerDNS signs on the fly; BIND would need key management and inline signing, a separate piece of work.)
- Secondaries (the DNS cluster, ADR-0108) work through the same zone setting: their addresses become `also-notify` and `allow-transfer`.
  The cluster's status check, which asks PowerDNS about zones' metadata, is not available.
- The agent's allow-list gains `named-checkzone`, `named-checkconf` and `rndc`; the system backup takes `xcp-zones.conf`, `named.conf.options`
  and the zone folder; the host information lists `bind9`.

## Not done

Switching a server between drivers, DNSSEC, dynamic updates, views, a BIND secondary role, zone transfers into XCP.

## Consequences

An operator can choose BIND at install time and everything above DNS (records, templates, import and export, DDNS, the
check from the internet, the cluster's secondary list) works as it does with PowerDNS, except DNSSEC. The driver is exercised against a real
BIND by `test/e2e/install/bind.sh` (a container installed with `--dns-driver bind`), separately from the main installer test, which stays on PowerDNS.
