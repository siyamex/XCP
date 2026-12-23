package agent

import (
	"context"
	"errors"
	"testing"
)

func TestCopyDatabaseRefusesOtherAccountsAndItself(t *testing.T) {
	b := &Backups{}
	for name, args := range map[string][3]string{
		"another account's source": {"alice", "bob_wp", "alice_wp2"},
		"another account's target": {"alice", "alice_wp", "bob_wp2"},
		"onto itself":              {"alice", "alice_wp", "alice_wp"},
		"bad account":              {"../x", "alice_wp", "alice_wp2"},
	} {
		if err := b.CopyDatabase(context.Background(), args[0], args[1], args[2]); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
