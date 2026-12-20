// Package nodetraffic counts the web, FTP and mail traffic of the accounts that live on nodes (ADR-0152, ADR-0161), and keeps their mail deliveries. The controller's xcp-logd reads this server's logs; a node's logs are
// on the node, so once a minute the controller asks each online node's agent for the lines its access logs gained since the last time and adds them up the same way.
package nodetraffic

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/logd"
	"github.com/siyamex/XCP/internal/store"
)

// JobCount is the job that does one round.
const JobCount = "nodes.traffic"

// maxRounds bounds how many chunks of one file one round reads, so a node that was away for days is caught up over several rounds.
const maxRounds = 16

// Service counts nodes' traffic.
type Service struct {
	db    *store.DB
	agent agentrpc.Client
	log   *slog.Logger

	mu    sync.Mutex
	mail  map[string]*logd.Mail // per node: Postfix's lines of a message come over several rounds (ADR-0161)
	fails []logd.Failure        // failed logins read in this round, from every node (ADR-0166)

	// Brute bans the addresses that fail to log in on the nodes too often; nil: nodes' failed logins are not counted.
	Brute *logd.Brute
}

// New returns the service; agent must be the node router.
func New(db *store.DB, ag agentrpc.Client, log *slog.Logger) *Service {
	return &Service{db: db, agent: ag, log: log}
}

// RegisterJobs adds the job handler.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobCount, 1, func(ctx context.Context, _ *jobs.Job, _ jobs.Reporter) (any, error) { return s.Count(ctx) })
}

// Schedule runs a round every minute.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	return sched.Every("* * * * *", JobCount, struct{}{})
}

// Result is what one round did.
type Result struct {
	Nodes  int      `json:"nodes"`
	Lines  int      `json:"lines"`
	Failed []string `json:"failed,omitempty"`
}

func key(node, file string) string { return "node:" + node + ":" + file }

// Count does one round over every online node. A node that does not answer is noted and skipped; its offsets stay, so nothing is lost or counted twice.
func (s *Service) Count(ctx context.Context) (Result, error) {
	var res Result
	nodes, err := s.db.Nodes(ctx)
	if err != nil {
		return res, err
	}
	s.mu.Lock()
	s.fails = nil
	s.mu.Unlock()
	for _, n := range nodes {
		if n.Status != store.NodeOnline {
			continue
		}
		res.Nodes++
		lines, err := s.node(ctx, n)
		res.Lines += lines
		if err != nil {
			res.Failed = append(res.Failed, n.Name+": "+err.Error())
			s.log.Warn("counting a node's traffic", "node", n.Name, "err", err)
		}
	}
	s.mu.Lock()
	fails := s.fails
	s.fails = nil
	s.mu.Unlock()
	if s.Brute != nil {
		s.Brute.Consider(ctx, fails)
	}
	return res, nil
}

func (s *Service) node(ctx context.Context, n store.Node) (int, error) {
	nctx := store.WithNode(ctx, n.ID)
	offs, err := store.LogOffsets(ctx, s.db.R)
	if err != nil {
		return 0, err
	}
	_, ran := offs[key(n.ID, "init")] // the first time a node is looked at, its logs are only marked: its past is not counted (as xcp-logd does for this server)
	sums := logd.Sums{}
	var next []store.LogOffset
	lines := 0
	// The web access logs, and the FTP transfer log (its times are read in this server's zone: shortcut, a node in another zone counts a transfer on the wrong day near midnight).
	for _, src := range []struct {
		source string
		add    func([]byte)
	}{
		{"", func(l []byte) { sums.AddWeb(l) }},
		{"ftp", func(l []byte) { sums.AddFTP(l, time.Local) }},
	} {
		list, err := s.agent.WebLogList(nctx, &agentv1.WebLogListRequest{Source: src.source})
		if err != nil {
			if src.source != "" {
				continue // an older node without the FTP log: its web traffic is still counted
			}
			return 0, err
		}
		for _, name := range list.GetNames() {
			k := key(n.ID, name)
			if src.source != "" {
				k = key(n.ID, src.source+":"+name)
			}
			o := offs[k]
			for range maxRounds {
				r, err := s.agent.WebLogRead(nctx, &agentv1.WebLogReadRequest{Name: name, Source: src.source, Inode: o.Inode, Offset: o.Offset, FromEnd: !ran})
				if err != nil {
					return lines, fmt.Errorf("%s: %w", name, err)
				}
				for line := range bytes.Lines(r.GetData()) {
					src.add(bytes.TrimRight(line, "\r\n"))
					lines++
				}
				more := len(r.GetData()) > 0 && (r.GetInode() != o.Inode || r.GetOffset() != o.Offset)
				o = store.LogOffset{Source: k, Inode: r.GetInode(), Offset: r.GetOffset()}
				if !more || !ran {
					break
				}
			}
			if o != offs[k] {
				next = append(next, o)
			}
		}
	}
	// The mail log (Postfix, in the node's journal): mail bytes, deliveries for "track delivery" and the bounce counting that holds an account (ADR-0161).
	deliveries, mailLines, mailCursor, err := s.mailLog(nctx, n.ID, offs[key(n.ID, "mail:journal")].Cursor, ran, sums)
	lines += mailLines
	if err != nil {
		s.log.Warn("reading a node's mail log", "node", n.Name, "err", err) // a node without a mail server: its web and FTP traffic still count
	} else if mailCursor != offs[key(n.ID, "mail:journal")].Cursor {
		next = append(next, store.LogOffset{Source: key(n.ID, "mail:journal"), Cursor: mailCursor})
	}
	if !ran {
		next = append(next, store.LogOffset{Source: key(n.ID, "init")})
	}
	if len(next) == 0 && len(sums) == 0 {
		return 0, nil
	}
	return lines, s.db.Tx(ctx, func(tx *sql.Tx) error {
		accounts, err := store.DomainAccounts(ctx, tx)
		if err != nil {
			return err
		}
		for k, c := range sums {
			acct := accounts[k.Domain]
			if acct == "" || !s.onNode(ctx, tx, acct, n.ID) {
				continue // not a domain of an account of this node
			}
			if err := store.AddUsage(ctx, tx, acct, store.Usage{Domain: k.Domain, Day: k.Day, Web: c.Web, Mail: c.Mail, FTP: c.FTP}); err != nil {
				return err
			}
		}
		ours := func(addr string) bool {
			_, d, _ := strings.Cut(strings.ToLower(addr), "@")
			acct := accounts[d]
			return acct != "" && s.onNode(ctx, tx, acct, n.ID)
		}
		var keep []store.MailDelivery
		for _, d := range deliveries {
			if ours(d.Sender) || ours(d.Recipient) || ours(d.OrigTo) { // only what concerns the node's own accounts
				keep = append(keep, d)
			}
		}
		if err := store.AddMailDeliveries(ctx, tx, keep); err != nil {
			return err
		}
		for _, o := range next {
			if err := store.SetLogOffset(ctx, tx, o); err != nil {
				return err
			}
		}
		return nil
	})
}

// mailLog reads what the node's mail log gained after cursor, adds the mail bytes to sums and returns the deliveries, the lines read and the new
// cursor. The first time (or before the node was looked at) it only learns where "now" is. A parser per node keeps a message's lines that span rounds.
func (s *Service) mailLog(ctx context.Context, nodeID, cursor string, ran bool, sums logd.Sums) ([]store.MailDelivery, int, string, error) {
	if !ran {
		cursor = ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mail == nil {
		s.mail = map[string]*logd.Mail{}
	}
	m := s.mail[nodeID]
	if m == nil {
		m = &logd.Mail{}
		s.mail[nodeID] = m
	}
	lines := 0
	for range maxRounds {
		r, err := s.agent.MailLogRead(ctx, &agentv1.MailLogReadRequest{Cursor: cursor})
		if err != nil {
			return nil, lines, cursor, err
		}
		for _, l := range r.GetLines() {
			at := time.UnixMicro(l.GetAtUnixMicro())
			if u := l.GetUnit(); u == "" || u == logd.MailUnit { // an older node sends Postfix's lines only, without the unit
				m.Line(sums, l.GetMessage(), at)
			}
			if f, ok := logd.ParseFailure(l.GetUnit(), l.GetMessage()); ok {
				f.At = at
				s.fails = append(s.fails, f)
			}
			lines++
		}
		more := len(r.GetLines()) > 0 && r.GetCursor() != cursor
		cursor = r.GetCursor()
		if !more {
			break
		}
	}
	d := m.Deliveries
	m.Deliveries = nil
	return d, lines, cursor, nil
}

// onNode tells whether the account lives on the node: a log line of a domain that belongs to an account elsewhere (a stale vhost) is not counted for it.
func (s *Service) onNode(ctx context.Context, tx *sql.Tx, accountID, nodeID string) bool {
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT node_id FROM accounts WHERE id = ?`, accountID).Scan(&id); err != nil {
		return false
	}
	return strings.EqualFold(id, nodeID)
}
