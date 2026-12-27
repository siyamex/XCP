# ADR-0201: Container apps with rootless Podman

- Status: accepted
- Date: 2026-12-27
- Feature: USR-APP-08 (P5)

## Context

Node.js, Python and Ruby apps (ADR-0059, ADR-0194) run code the customer uploads. Many things people want to host ship as a
container image instead. Running images must not give the customer root, a daemon shared with others, or a way out of their
account's limits.

## Decision

- **The kind.** Apps gain a fourth kind, `container`:
  - the entry is the image's full name with its registry (`docker.io/library/nginx:1.27`, a tag or a digest), checked against a
    strict pattern, which also keeps it safe in the unit and the pull's shell line;
  - the mode is the port the image listens on;
  - the app's folder is mounted as the container's `/data`.

  The table's CHECKs are rebuilt for this (migration 0115).
- **Who may.** A package allows containers with the new `containers` feature, which is off in the default list. Without it,
  creating one is refused (409 `not_allowed`), for admins too. Apps already made keep running if the feature is taken away later.
- **How it runs.** Rootless Podman runs as the account, in the account's own systemd unit inside its slice, like the other
  apps:
  - `podman run --rm --replace --pull=never --cgroups=disabled` publishes `127.0.0.1:<app port>:<image port>` with
    `rootlessport`, and the domain already proxies to that port;
  - the app's environment variables come from the unit's root-only `EnvironmentFile`, passed in by name, and `PORT` is the
    image's port;
  - with `--cgroups=disabled` and the cgroupfs manager, the container stays in the unit's cgroup, under the account's CPU,
    memory and process limits, and needs no systemd session of the account;
  - the runtime folder is `/run/xcp-podman/<user>` (`RuntimeDirectory`, preserved across restarts);
  - `ExecStartPre` makes the data folder as the account.
- **Why `NoNewPrivileges` is off.** These units, and the pull, run without `NoNewPrivileges`, because `newuidmap` must map the
  account's subordinate IDs. The rest of the hardening stays: `ProtectSystem=full`, `PrivateTmp`.
- **Subordinate IDs.**
  - The container's root is the account itself, and the container's other users are the account's own subordinate IDs.
  - Debian's and Ubuntu's `useradd` already gives each account a range. For an account without one, the agent adds
    `100000 + uid × 65536` (65536 IDs), which lies above `useradd`'s `SUB_UID_MAX`, so the two never overlap.
- **Installing.** The app's install step (Pull image) runs `podman pull` as the account. Images live in the account's home, so
  they count against its disk quota.
- **The installer.** It adds `podman`, `uidmap`, `slirp4netns` and `passt` on Debian and Ubuntu. The apps page shows Podman's
  version, and offers the kind only where Podman is installed.

## Consequences

- No Compose, no several containers per app, no private registries with credentials, and no published ports other than the
  one that is proxied.
- A container can reach the internet. It cannot reach the server's own loopback, which is Podman's rootless default.
- AlmaLinux is not covered: the installer adds no Podman there yet.
- On the test server (Ubuntu 24.04, Podman 4.9.3, in WSL):
  - with the feature on, `traefik/whoami` pulled and ran as the account, in its slice, behind `rootlessport` on 127.0.0.1;
  - the domain served it, with the app's variable inside;
  - removing the app removed the unit and the container;
  - with the feature off, creating one was refused.
