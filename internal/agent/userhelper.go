package agent

import (
	"context"
	"io/fs"
	"os"
	"sync"

	"github.com/siyamex/XCP/internal/validate"
)

// helperMu serialises helper starts.
var helperMu sync.Mutex

// UserHelperSocket is where an account's file helper listens (ADR-0009).
func UserHelperSocket(username string) string { return UserHelperDir + "/" + username + ".sock" }

// UserTerminalSocket is where an account's web terminal helper listens
// (ADR-0042).
func UserTerminalSocket(username string) string { return UserHelperDir + "/" + username + ".term" }

// UserHelperDir holds the helpers' sockets: root and the xcp group only.
const UserHelperDir = "/run/xcp-userd"

func userHelperUnits(username string, terminal bool) (socket, service, path string) {
	if terminal {
		return "xcp-term@" + username + ".socket", "xcp-term@" + username + ".service", UserTerminalSocket(username)
	}
	return "xcp-userd@" + username + ".socket", "xcp-userd@" + username + ".service", UserHelperSocket(username)
}

// Root terminal (ADM-SRV-10, ADR-0055).
const (
	RootTerminalSocket = UserHelperDir + "/root.term"
	rootTerminalUnit   = "xcp-term-root.socket"
)

// StartRootTerminal starts the root terminal's socket; systemd starts the
// helper, as root, on the first connection.
func (a *Accounts) StartRootTerminal(ctx context.Context) error {
	helperMu.Lock()
	defer helperMu.Unlock()
	if st, err := a.Services.Status(ctx, rootTerminalUnit); err == nil && (st.ActiveState == "inactive" || st.ActiveState == "failed") {
		if fi, err := os.Lstat(RootTerminalSocket); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			if err := os.Remove(RootTerminalSocket); err != nil {
				return err
			}
		}
	}
	return a.Services.Do(ctx, rootTerminalUnit, ActionStart)
}

// StartUserHelper starts an account's file helper socket, or with terminal
// its web terminal socket; systemd starts the helper, as the account's
// user, on the first connection.
func (a *Accounts) StartUserHelper(ctx context.Context, username string, terminal bool) error {
	if err := validate.Username(username); err != nil {
		return invalid("username: %v", err)
	}
	u, err := lookup(username)
	if err != nil {
		return err
	}
	if u == nil || u.Name != AccountMarker {
		return ErrNotOurUser
	}
	socket, _, path := userHelperUnits(username, terminal)
	// One start at a time: the panel asks for several files at once, and a
	// second start must not take the socket systemd is just making for stale.
	helperMu.Lock()
	defer helperMu.Unlock()
	// A socket file left by an earlier helper (or an earlier account of the
	// same name) is in the way: systemd would not replace it.
	if st, err := a.Services.Status(ctx, socket); err == nil && (st.ActiveState == "inactive" || st.ActiveState == "failed") {
		if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return a.Services.Do(ctx, socket, ActionStart)
}

// stopUserHelper stops an account's file and terminal helpers and their
// sockets (when the account is suspended or removed; open terminals end).
// A helper that never ran is no error.
func (a *Accounts) stopUserHelper(ctx context.Context, username string) {
	for _, terminal := range []bool{false, true} {
		socket, service, _ := userHelperUnits(username, terminal)
		for _, unit := range []string{service, socket} {
			_ = a.Services.Do(ctx, unit, ActionStop)
		}
	}
}
