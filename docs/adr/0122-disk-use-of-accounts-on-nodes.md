# ADR-0122: Disk use of accounts on nodes

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), second stage

## Context

An account on a node (ADR-0119) showed no disk use in the usage list, and its disk-limit alert (account at its package's space) could not fire,
because the panel read the measure of this server's agent only.

## Decision

`agentrpc.AccountDisk` asks this server's agent and the agent of every node that has an account for the accounts' disk use (`ServerStatus`, sent
to the node by naming it in the call's context) and merges the answers. The usage list (admin and reseller) and the quota alert use it. A node that
does not answer leaves its accounts without a figure (as an account not measured yet), and an alert is not resolved by that: the quota check still
fails only when this server's own measure fails.

## Not done

Traffic (web, mail and FTP bytes) is read from this server's logs and stays empty for accounts on nodes; so do the resource history (`internal/resources`)
and the server information page's account list. These need the node's `xcp-logd` to report to the panel.
