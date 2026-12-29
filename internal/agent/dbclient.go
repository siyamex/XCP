package agent

import (
	"strconv"

	"github.com/siyamex/XCP/internal/execx"
)

// Running dumps (ADR-0244). A dump is the customer's text, and the database
// clients run more than SQL from it: "\! command", "\. file", "edit", LOAD
// DATA LOCAL. So a client never runs one as root: it runs as the account.

// SetprivPath is util-linux's setpriv.
const SetprivPath = "/usr/bin/setpriv"

// asAccount wraps argv for systemd-run, so that it runs as the account in the
// account's slice, without root's groups and with no way back to more rights.
// A scope and not a service: it keeps the caller's environment, which holds a
// password, out of the unit and the command line, where others could read it.
// systemd-run's own --uid keeps root's supplementary groups in a scope;
// setpriv does not.
func asAccount(username string, uid, gid int, argv ...string) []string {
	return append([]string{
		"--scope", "--quiet", "--collect", "--slice=" + SliceName(username), "--",
		SetprivPath, "--reuid=" + strconv.Itoa(uid), "--regid=" + strconv.Itoa(gid), "--init-groups", "--no-new-privs", "--",
	}, argv...)
}

// clientEnv is the environment of a client that runs a dump: no option file
// of the account's home, and no editor.
func clientEnv(password string) []string {
	return append(append([]string{}, execx.SafeEnv...), "HOME=/nonexistent", "EDITOR=/bin/false", "VISUAL=/bin/false", password)
}

// mariadbDumpFlags keep a dump to SQL. A client too old to know --sandbox
// (before 10.5.25, 10.6.18 and 10.11.8) refuses to start, which is what we want.
var mariadbDumpFlags = []string{"--sandbox", "--skip-local-infile", "--default-character-set=utf8mb4", "--max-allowed-packet=256M"}
