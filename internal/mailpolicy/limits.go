package mailpolicy

// LimitsDir holds one file per account with its sending limit and its mailbox logins (ADR-0160): the agent writes them on every server, and
// xcp-mailpolicy reads them on a node, which has no panel database. root:<service user> 0640: logins are not secret, passwords are elsewhere.
const LimitsDir = "/var/lib/xcp/mail-limits"

// Limits is one account's file in LimitsDir.
type Limits struct {
	Account string   `json:"account"`
	PerHour int64    `json:"per_hour"` // recipients per hour; 0: no limit
	Held    bool     `json:"held"`
	Logins  []string `json:"logins"`  // local@domain of every mailbox that may sign in
	Domains []string `json:"domains"` // the account's domains: no other account may send as them (ADR-0269)
}
