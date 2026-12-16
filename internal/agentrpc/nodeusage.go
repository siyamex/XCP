package agentrpc

import (
	"context"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/store"
)

// AccountDisk is each account's disk use in bytes, from this server and from every node named (an account on a node is measured by its node's
// agent, ADR-0122), and when this server's measure was taken (unix seconds, 0 if unknown). A node that does not answer leaves its accounts out.
func AccountDisk(ctx context.Context, c Client, nodes []string) (map[string]int64, int64) {
	out := map[string]int64{}
	var at int64
	if st, err := c.ServerStatus(ctx, &agentv1.ServerStatusRequest{}); err == nil {
		for _, a := range st.GetAccounts() {
			out[a.GetUsername()] = a.GetBytes()
		}
		at = st.GetAccountsAtUnix()
	}
	for _, id := range nodes {
		if st, err := c.ServerStatus(store.WithNode(ctx, id), &agentv1.ServerStatusRequest{}); err == nil {
			for _, a := range st.GetAccounts() {
				out[a.GetUsername()] = a.GetBytes()
			}
		}
	}
	return out, at
}
