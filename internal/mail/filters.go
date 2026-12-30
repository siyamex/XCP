package mail

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Filters are a mailbox's own filters (USR-MAIL-07): rules, or a Sieve
// script written by hand (raw set: used instead of the rules).
type Filters struct {
	Rules []FilterRule `json:"rules"`
	Raw   string       `json:"raw"`
	JobID string       `json:"job_id,omitempty"`
}

// FilterRule is one rule; see agent.FilterRule.
type FilterRule struct {
	Name       string            `json:"name"`
	Any        bool              `json:"any"`
	Conditions []FilterCondition `json:"conditions"`
	Action     string            `json:"action"`
	Folder     string            `json:"folder"`
	Stop       bool              `json:"stop"`
}

// FilterCondition is one test of a rule; see agent.FilterCondition.
type FilterCondition struct {
	Field  string `json:"field"`
	Header string `json:"header"`
	Op     string `json:"op"`
	Value  string `json:"value"`
}

func (f Filters) empty() bool { return f.Raw == "" && len(f.Rules) == 0 }

func (f Filters) agent() agent.MailFilters {
	out := agent.MailFilters{Raw: f.Raw}
	for _, r := range f.Rules {
		ar := agent.FilterRule{Name: r.Name, Any: r.Any, Action: r.Action, Folder: r.Folder, Stop: r.Stop}
		for _, c := range r.Conditions {
			ar.Conditions = append(ar.Conditions, agent.FilterCondition(c))
		}
		out.Rules = append(out.Rules, ar)
	}
	return out
}

func (f Filters) proto() *agentv1.MailFilters {
	out := &agentv1.MailFilters{Raw: f.Raw}
	for _, r := range f.Rules {
		pr := &agentv1.MailFilterRule{Name: r.Name, Any: r.Any, Action: r.Action, Folder: r.Folder, Stop: r.Stop}
		for _, c := range r.Conditions {
			pr.Conditions = append(pr.Conditions, &agentv1.MailFilterCondition{Field: c.Field, Header: c.Header, Op: c.Op, Value: c.Value})
		}
		out.Rules = append(out.Rules, pr)
	}
	return out
}

func decodeFilters(data string) Filters {
	f := Filters{Rules: []FilterRule{}}
	if data != "" {
		_ = json.Unmarshal([]byte(data), &f)
	}
	if f.Rules == nil {
		f.Rules = []FilterRule{}
	}
	for i := range f.Rules {
		if f.Rules[i].Conditions == nil {
			f.Rules[i].Conditions = []FilterCondition{}
		}
	}
	return f
}

// Filters returns a mailbox's filters.
func (s *Service) Filters(ctx context.Context, p *auth.Principal, mailboxID string) (Filters, error) {
	m, _, _, _, err := s.ownMailbox(ctx, p, mailboxID)
	if err != nil {
		return Filters{}, err
	}
	data, err := s.db.MailboxFilters(ctx, m.ID)
	if err != nil {
		return Filters{}, err
	}
	return decodeFilters(data), nil
}

// SetFilters checks a mailbox's filters, compiling them on the server, then
// saves and applies them. No rules and no script removes them.
func (s *Service) SetFilters(ctx context.Context, c auth.Client, p *auth.Principal, mailboxID string, in Filters) (Filters, error) {
	m, a, _, domain, err := s.ownMailbox(ctx, p, mailboxID)
	if err != nil {
		return Filters{}, err
	}
	address := m.LocalPart + "@" + domain
	in, data, err := s.checkFilters(ctx, address, in, agent.MaxFilterRules)
	if err != nil {
		return Filters{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetMailboxFilters(ctx, tx, m.ID, data, time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "mail.filters.set", a.ID, "mailbox", m.ID, map[string]any{
			"address": address, "rules": len(in.Rules), "raw": in.Raw != "",
		}))
	})
	if err != nil {
		return Filters{}, err
	}
	out := decodeFilters(data)
	out.JobID = jobID
	return out, nil
}

// checkFilters tidies filters, compiles them on the server as address's, and returns them with what to store.
func (s *Service) checkFilters(ctx context.Context, address string, in Filters, most int) (Filters, string, error) {
	in.JobID = ""
	in.Raw = strings.ReplaceAll(in.Raw, "\r\n", "\n")
	if strings.TrimSpace(in.Raw) == "" {
		in.Raw = ""
	}
	for i := range in.Rules {
		in.Rules[i].Name, in.Rules[i].Folder = strings.TrimSpace(in.Rules[i].Name), strings.TrimSpace(in.Rules[i].Folder)
	}
	if len(in.Rules) > most {
		return in, "", filterErr("at most " + strconv.Itoa(most) + " rules")
	}
	if err := agent.CheckFilters(in.agent()); err != nil {
		return in, "", filterErr(err.Error())
	}
	if in.empty() {
		return in, "", nil
	}
	if _, err := s.agent.MailFiltersCheck(ctx, &agentv1.MailFiltersCheckRequest{Address: address, Filters: in.proto()}); err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return in, "", filterErr(status.Convert(err).Message())
		}
		return in, "", err
	}
	b, err := json.Marshal(Filters{Rules: in.Rules, Raw: in.Raw})
	return in, string(b), err
}

// AccountFilters returns the rules for every mailbox of an account (ADR-0252).
func (s *Service) AccountFilters(ctx context.Context, p *auth.Principal, accountID string) (Filters, error) {
	a, _, err := s.access(ctx, p, accountID)
	if err != nil {
		return Filters{}, err
	}
	data, err := store.AccountWideFilters(ctx, s.db.R, a.ID)
	return decodeFilters(data), err
}

// SetAccountFilters checks, saves and applies the rules for every mailbox of an account: they run before each mailbox's own rules. A
// mailbox with a script of its own does not get them.
func (s *Service) SetAccountFilters(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in Filters) (Filters, error) {
	a, _, err := s.forChange(ctx, p, accountID)
	if err != nil {
		return Filters{}, err
	}
	if strings.TrimSpace(in.Raw) != "" {
		return Filters{}, filterErr("rules only: a script belongs to one mailbox")
	}
	in, data, err := s.checkFilters(ctx, "all@"+a.PrimaryDomain, in, agent.MaxAccountRules)
	if err != nil {
		return Filters{}, err
	}
	var jobID string
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetAccountWideFilters(ctx, tx, a.ID, data, time.Now().UTC()); err != nil {
			return err
		}
		if jobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "mail.filters.set", a.ID, "account", a.ID, map[string]any{"rules": len(in.Rules)}))
	})
	if err != nil {
		return Filters{}, err
	}
	out := decodeFilters(data)
	out.JobID = jobID
	return out, nil
}

// withAccountRules puts the account's rules before a mailbox's own.
func (f Filters) withAccountRules(rules []FilterRule) Filters {
	if f.Raw == "" {
		f.Rules = append(slices.Clone(rules), f.Rules...)
	}
	return f
}

func filterErr(msg string) error {
	return &validate.Error{Field: "filters", Code: validate.CodeFormat, Message: strings.TrimPrefix(msg, agent.ErrInvalidRequest.Error()+": ")}
}
