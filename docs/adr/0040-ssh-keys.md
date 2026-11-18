# ADR-0040: SSH keys of accounts

Status: accepted (2026-11-18)

## Context

USR-ADV-02: customers manage their SSH keys, generate key pairs and see how
to connect. The package already says whether an account gets a shell
(none, jailed, full; P1), but nothing put keys on the server.

## Decision

- **The panel owns `~/.ssh/authorized_keys`.** Keys live in `ssh_keys`
  (migration 0032) and the agent's `SSHKeysApply` writes the file with
  exactly those keys after a header saying so. Hand edits are overwritten
  at the next change: one source of truth, as for the other per-account
  files (ADR-0004).
- **What is accepted.** One key per line in authorized_keys form, parsed
  with `x/crypto/ssh`, written back in its canonical form with a cleaned
  comment. Ed25519, ECDSA, security keys (sk-*) and RSA from 2048 bits.
  Options (`command=`, `from=`, ...) are refused: they belong to an admin
  setting up a special key, not to a form.
- **Generated pairs.** Ed25519, made in the panel, the private key in the
  OpenSSH format (encrypted when a passphrase is given) in the answer only,
  with `Cache-Control: no-store`; only the public key is stored.
- **Writing safely.** The agent runs as root and writes into a home the
  account controls: through `fsx` beneath the home (no links followed), the
  folder `.ssh` made 0700 if missing and refused if it is anything but a
  folder, the file 0600, both owned by the account's user.
- **When keys are on the server.** Not while the account is suspended
  (locked accounts can still use keys for tunnels through PAM), and not when
  the package gives no shell or the feature list lacks `ssh`. The keys stay
  in the panel and come back with the shell.
- The keys are account data and go with backups; the file itself is also
  in the home folder of a backup.

## Not done

- The jailed shell: a package's "jailed" still runs `/bin/bash`.
- A web terminal, per-key options, SSH certificates.
