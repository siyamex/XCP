package install

// JailShell is the login shell of accounts with a jailed shell (ADR-0041):
// it starts bash in a bubblewrap sandbox that sees the account's home
// read-write, the system's programs read-only, its own /tmp and processes,
// and an /etc with only what programs need (no other accounts, no shadow).
// sshd runs commands, scp and the SFTP server through it, so they are
// jailed too. It never falls back to an unjailed shell.
const JailShell = "/usr/sbin/xcp-jailsh"

const jailShell = `#!/bin/sh
# Managed by XCP (xcp-install; ADR-0041): the login shell of accounts with a
# jailed shell. It never falls back to an unjailed shell.
set -eu
u=$(id -un)
h=$(getent passwd "$u" | cut -d: -f6)
[ -n "$h" ] && [ -d "$h" ] || { echo "xcp-jailsh: no home folder" >&2; exit 1; }
pw=$(getent passwd "$u" | awk -F: -v OFS=: '{ $7 = "/bin/bash"; print }')
gr=$(getent group "$(id -gn)")
if [ $# -eq 0 ]; then set -- -l; fi
exec /usr/bin/bwrap \
  --ro-bind /usr /usr \
  --symlink usr/bin /bin --symlink usr/sbin /sbin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
  --dir /etc \
  --ro-bind-try /etc/alternatives /etc/alternatives --ro-bind-try /etc/bash.bashrc /etc/bash.bashrc \
  --ro-bind-try /etc/profile /etc/profile --ro-bind-try /etc/profile.d /etc/profile.d \
  --ro-bind-try /etc/inputrc /etc/inputrc --ro-bind-try /etc/terminfo /etc/terminfo \
  --ro-bind-try /etc/ssl /etc/ssl --ro-bind-try /etc/ca-certificates /etc/ca-certificates \
  --ro-bind-try /etc/resolv.conf /etc/resolv.conf --ro-bind-try /etc/hosts /etc/hosts \
  --ro-bind-try /etc/host.conf /etc/host.conf --ro-bind-try /etc/nsswitch.conf /etc/nsswitch.conf \
  --ro-bind-try /etc/localtime /etc/localtime --ro-bind-try /etc/timezone /etc/timezone \
  --ro-bind-try /etc/ld.so.cache /etc/ld.so.cache --ro-bind-try /etc/ld.so.conf /etc/ld.so.conf --ro-bind-try /etc/ld.so.conf.d /etc/ld.so.conf.d \
  --ro-bind-try /etc/php /etc/php --ro-bind-try /etc/mysql /etc/mysql --ro-bind-try /etc/gitconfig /etc/gitconfig \
  --ro-bind-try /etc/vim /etc/vim --ro-bind-try /etc/nanorc /etc/nanorc \
  --ro-bind-try /etc/mime.types /etc/mime.types --ro-bind-try /etc/protocols /etc/protocols --ro-bind-try /etc/services /etc/services   --ro-bind-try /etc/apt /etc/apt \
  --file 8 /etc/passwd --file 9 /etc/group \
  --dir /home --bind "$h" "$h" \
  --dev /dev --proc /proc --tmpfs /tmp --dir /var --tmpfs /var/tmp --tmpfs /run \
  --ro-bind-try /run/mysqld /run/mysqld --ro-bind-try /var/lib/command-not-found /var/lib/command-not-found   --setenv MOTD_SHOWN xcp \
  --unshare-pid --unshare-ipc --unshare-uts --unshare-cgroup-try --die-with-parent \
  --hostname jail --chdir "$h" \
  --setenv HOME "$h" --setenv SHELL /bin/bash --setenv USER "$u" --setenv LOGNAME "$u" \
  /bin/bash "$@" 8<<EOF 9<<EOG
root:x:0:0:root:/root:/usr/sbin/nologin
$pw
nobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin
EOF
root:x:0:
$gr
nogroup:x:65534:
EOG
`
