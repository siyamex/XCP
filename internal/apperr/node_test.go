package apperr

import (
	"errors"
	"testing"
)

func TestNotOnNode(t *testing.T) {
	if err := NotOnNode("", "the file manager"); err != nil {
		t.Errorf("an account on this server: %v", err)
	}
	err := NotOnNode("n1", "the file manager")
	var c *Conflict
	if !errors.As(err, &c) || c.Code != "node_unsupported" || c.Message == "" {
		t.Errorf("an account on a node: %v", err)
	}
}
