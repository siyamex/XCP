package databases

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// MariaDB's process list, killing a query or a connection, and the slow query
// log (ADM-DB-03, ADR-0077). Admins only.

// Process is one connection of MariaDB, with the account its user belongs to.
type Process struct {
	ID        int64  `json:"id"`
	User      string `json:"user"`
	Host      string `json:"host"`
	DB        string `json:"db"`
	Command   string `json:"command"`
	State     string `json:"state"`
	Info      string `json:"info"` // the statement, cut; empty when idle
	TimeSec   int64  `json:"time_sec"`
	AccountID string `json:"account_id,omitempty"`
	Account   string `json:"account,omitempty"`
	Protected bool   `json:"protected"` // the server's own: it cannot be killed
}

// SlowQuery is one entry of the slow query log.
type SlowQuery struct {
	At           int64   `json:"at"`
	User         string  `json:"user"`
	Host         string  `json:"host"`
	DB           string  `json:"db"`
	QueryTime    float64 `json:"query_time"`
	LockTime     float64 `json:"lock_time"`
	RowsSent     int64   `json:"rows_sent"`
	RowsExamined int64   `json:"rows_examined"`
	SQL          string  `json:"sql"`
	AccountID    string  `json:"account_id,omitempty"`
	Account      string  `json:"account,omitempty"`
}

// SlowLog says whether the slow query log is on and what it has lately.
type SlowLog struct {
	Enabled       bool        `json:"enabled"`
	File          string      `json:"file"`
	LongQueryTime float64     `json:"long_query_time"`
	Missing       bool        `json:"missing"`
	Entries       []SlowQuery `json:"entries"`
}

// owners maps a database user (alice_wp) to its account by the name before
// the first underscore.
func (s *Service) owners(ctx context.Context) (func(user string) (id, name string), error) {
	list, err := s.db.ListAccounts(ctx, store.AccountFilter{OwnerID: "*"})
	if err != nil {
		return nil, err
	}
	by := make(map[string]store.Account, len(list))
	for _, a := range list {
		by[a.Username] = a
	}
	return func(user string) (string, string) {
		prefix, _, ok := strings.Cut(user, "_")
		if !ok {
			return "", ""
		}
		a, found := by[prefix]
		if !found {
			return "", ""
		}
		return a.ID, a.Username
	}, nil
}

func notInstalled(err error) error {
	if status.Code(err) == codes.NotFound {
		return apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	return err
}

// Processes lists the connections to MariaDB, the longest running first.
func (s *Service) Processes(ctx context.Context, p *auth.Principal) ([]Process, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	res, err := s.agent.MySQLProcesses(ctx, &agentv1.MySQLProcessesRequest{})
	if err != nil {
		return nil, notInstalled(err)
	}
	own, err := s.owners(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Process, 0, len(res.GetProcesses()))
	for _, r := range res.GetProcesses() {
		pr := Process{
			ID: r.GetId(), User: r.GetUser(), Host: r.GetHost(), DB: r.GetDb(), Command: r.GetCommand(), State: r.GetState(),
			Info: r.GetInfo(), TimeSec: r.GetTimeSec(),
		}
		pr.AccountID, pr.Account = own(pr.User)
		pr.Protected = agent.CheckKillable(pr.User) != nil
		out = append(out, pr)
	}
	return out, nil
}

// Kill ends a statement (queryOnly) or a whole connection.
func (s *Service) Kill(ctx context.Context, c auth.Client, p *auth.Principal, id int64, queryOnly bool) error {
	if err := admin(p); err != nil {
		return err
	}
	if id <= 0 {
		return &validate.Error{Field: "id", Code: validate.CodeFormat, Message: "not a connection number"}
	}
	// Who it is, for the audit log and so that the server's own are refused with a clear message.
	var user string
	if res, err := s.agent.MySQLProcesses(ctx, &agentv1.MySQLProcessesRequest{}); err == nil {
		for _, r := range res.GetProcesses() {
			if r.GetId() == id {
				user = r.GetUser()
			}
		}
	}
	if _, err := s.agent.MySQLKill(ctx, &agentv1.MySQLKillRequest{Id: id, QueryOnly: queryOnly}); err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return &validate.Error{Field: "id", Code: validate.CodeFormat, Message: status.Convert(err).Message()}
		}
		return notInstalled(err)
	}
	own, err := s.owners(ctx)
	if err != nil {
		return err
	}
	accountID, account := own(user)
	return s.audit.Record(ctx, event(c, p, "database.kill", accountID, "database_process", "", map[string]any{
		"connection": id, "user": user, "account": account, "query_only": queryOnly,
	}))
}

// SlowLog returns the state of the slow query log and its newest entries.
func (s *Service) SlowLog(ctx context.Context, p *auth.Principal) (SlowLog, error) {
	if err := admin(p); err != nil {
		return SlowLog{}, err
	}
	res, err := s.agent.MySQLSlowLog(ctx, &agentv1.MySQLSlowLogRequest{})
	if err != nil {
		return SlowLog{}, notInstalled(err)
	}
	own, err := s.owners(ctx)
	if err != nil {
		return SlowLog{}, err
	}
	out := SlowLog{Enabled: res.GetEnabled(), File: res.GetFile(), LongQueryTime: res.GetLongQueryTime(), Missing: res.GetMissing(), Entries: []SlowQuery{}}
	for _, e := range res.GetEntries() {
		q := SlowQuery{
			At: e.GetAt(), User: e.GetUser(), Host: e.GetHost(), DB: e.GetDb(), QueryTime: e.GetQueryTime(), LockTime: e.GetLockTime(),
			RowsSent: e.GetRowsSent(), RowsExamined: e.GetRowsExamined(), SQL: e.GetSql(),
		}
		q.AccountID, q.Account = own(q.User)
		out.Entries = append(out.Entries, q)
	}
	return out, nil
}
