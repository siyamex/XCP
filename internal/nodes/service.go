package nodes

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/secretbox"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds and defaults.
const (
	MaxNodes    = 20
	DefaultPort = 2444
	// DefaultReversePort is where the panel listens for nodes that dial it (ADR-0154).
	DefaultReversePort = 2445
	maxName            = 60
	pingTimeout        = 5 * time.Second
)

// Service keeps the nodes, the panel's authority for them, and the connections to them.
type Service struct {
	db      *store.DB
	audit   *audit.Recorder
	box     *secretbox.Box
	Log     *slog.Logger
	Version string // the panel's; a node of another version is refused
	Now     func() time.Time
	// RenewBefore is how long before a certificate ends it is replaced; 0: 30 days.
	RenewBefore time.Duration

	mu     sync.Mutex
	rev    reverseState
	conns  map[string]*conn
	ends   map[string]time.Time // when each node's certificate ends, as seen at the last look
	active struct {
		at time.Time
		v  bool
	}
}

type conn struct {
	cc  *grpc.ClientConn
	sig string // what it was made from: when that changes, the connection is made again
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder, box *secretbox.Box, version string) *Service {
	return &Service{db: db, audit: rec, box: box, Version: version, Now: time.Now, conns: map[string]*conn{}}
}

// Node is a node as the admin sees it.
type Node struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Address     string     `json:"address"`
	PublicIP    string     `json:"public_ip"`
	Status      string     `json:"status"`
	Detail      string     `json:"detail"`
	Version     string     `json:"version"`
	Hostname    string     `json:"hostname"`
	Outbound    bool       `json:"outbound"` // the node dials the panel; Address is then the panel's address as the node reaches it
	Accounts    int        `json:"accounts"`
	Group       string     `json:"group"`        // server group packages place accounts in (ADR-0227); "" none
	MaxAccounts int        `json:"max_accounts"` // 0: no limit
	LastSeenAt  *time.Time `json:"last_seen_at,omitempty"`
}

// Input makes or changes a node.
type Input struct {
	Name     string `json:"name"`
	Address  string `json:"address"` // host or host:port of the node's agent (2444 by default)
	PublicIP string `json:"public_ip"`
	// Outbound is for a node that cannot be reached (behind NAT): it dials the panel, whose address as the node reaches it is Address (port 2445 by default). Fixed when the node is made.
	Outbound bool `json:"outbound"`
	// Group is the server group the node is in; a package that names it has new accounts placed on the least-loaded node of it (ADR-0227).
	Group       string `json:"group"`
	MaxAccounts int    `json:"max_accounts"` // accounts the node takes, 0: no limit
}

var groupRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// MaxCapacity bounds a node's account limit.
const MaxCapacity = 100000

func checkGroup(in Input) (string, int, error) {
	g := strings.ToLower(strings.TrimSpace(in.Group))
	if g != "" && !groupRe.MatchString(g) {
		return "", 0, bad("group", "a group name of lowercase letters, digits and dashes")
	}
	if in.MaxAccounts < 0 || in.MaxAccounts > MaxCapacity {
		return "", 0, bad("max_accounts", "0 (no limit) to 100000")
	}
	return g, in.MaxAccounts, nil
}

// Bundle is what the node needs to be set up: the authority, its certificate and key. It is shown once; the panel keeps no copy of the key.
type Bundle struct {
	CA     string `json:"ca"`
	Cert   string `json:"cert"`
	Key    string `json:"key"`
	Listen string `json:"listen"`
	// Connect is the panel's address an outbound node dials (host:port); Listen is empty then.
	Connect string `json:"connect,omitempty"`
	Command string `json:"command"`
}

func admin(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return apperr.ErrForbidden
	}
	return nil
}

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "node", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

func (s *Service) seal(ad, v string) string {
	return base64.StdEncoding.EncodeToString(s.box.Seal([]byte(v), []byte("node-pki:"+ad)))
}

func (s *Service) open(ad, v string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return "", err
	}
	b, err := s.box.Open(raw, []byte("node-pki:"+ad))
	return string(b), err
}

// pki returns the authority and the panel's certificate, making them the first time.
func (s *Service) pki(ctx context.Context) (ca, client Keys, err error) {
	p, err := s.db.NodePKI(ctx)
	if errors.Is(err, store.ErrNotFound) {
		now := s.Now()
		if ca, err = NewCA(now); err != nil {
			return ca, client, err
		}
		if client, err = IssueController(ca, now); err != nil {
			return ca, client, err
		}
		if err = s.db.Tx(ctx, func(tx *sql.Tx) error {
			return store.PutNodePKI(ctx, tx, &store.NodePKI{CACert: ca.Cert, CAKey: s.seal("ca", ca.Key), ClientCert: client.Cert, ClientKey: s.seal("client", client.Key)})
		}); err != nil {
			return ca, client, err
		}
		p, err = s.db.NodePKI(ctx) // another request may have made it first: use the stored one
	}
	if err != nil {
		return ca, client, err
	}
	ca.Cert, client.Cert = p.CACert, p.ClientCert
	if ca.Key, err = s.open("ca", p.CAKey); err != nil {
		return ca, client, err
	}
	client.Key, err = s.open("client", p.ClientKey)
	return ca, client, err
}

// splitAddress checks "host" or "host:port" and returns host and the address with its port.
func splitAddress(a string) (host, addr string, err error) { return splitAddressPort(a, DefaultPort) }

// splitAddressPort is splitAddress with the port to use when there is none.
func splitAddressPort(a string, def int) (host, addr string, err error) {
	a = strings.TrimSpace(a)
	host, port := a, strconv.Itoa(def)
	if h, p, e := net.SplitHostPort(a); e == nil {
		host, port = h, p
	}
	if n, e := strconv.Atoi(port); e != nil || n < 1 || n > 65535 {
		return "", "", bad("address", "a port from 1 to 65535")
	}
	if _, e := validate.IP(host); e != nil {
		if d, e := validate.Domain(host); e != nil || d != strings.ToLower(host) {
			return "", "", bad("address", "a host name or an IP address, with a port if it is not "+strconv.Itoa(def))
		}
		host = strings.ToLower(host)
	}
	return host, net.JoinHostPort(host, port), nil
}

func cleanName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len([]rune(s)) > maxName || strings.ContainsFunc(s, unicode.IsControl) {
		return "", bad("name", "a name of up to 60 characters")
	}
	return s, nil
}

func (s *Service) view(ctx context.Context, n store.Node) (Node, error) {
	cnt, err := s.db.AccountsOnNode(ctx, n.ID)
	return Node{ID: n.ID, Name: n.Name, Address: n.Address, PublicIP: n.PublicIP, Status: n.Status, Detail: n.Detail, Version: n.Version, Hostname: n.Hostname, Outbound: n.Outbound, Accounts: cnt, Group: n.Group, MaxAccounts: n.MaxAccounts, LastSeenAt: n.LastSeenAt}, err
}

func (s *Service) bundle(ca Keys, n *store.Node) (*Bundle, error) {
	if n.Outbound {
		k, err := IssueOutboundNode(ca, s.Now(), n.ID)
		if err != nil {
			return nil, err
		}
		return &Bundle{CA: ca.Cert, Cert: k.Cert, Key: k.Key, Connect: n.Address, Command: "xcp-install --node --node-bundle node-bundle.json"}, nil
	}
	host, addr, err := splitAddress(n.Address)
	if err != nil {
		return nil, err
	}
	k, err := IssueNode(ca, s.Now(), host)
	if err != nil {
		return nil, err
	}
	_, port, _ := net.SplitHostPort(addr)
	return &Bundle{CA: ca.Cert, Cert: k.Cert, Key: k.Key, Listen: ":" + port, Command: "xcp-install --node --node-bundle node-bundle.json"}, nil
}

func (s *Service) checkPublicIP(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	ip, err := validate.IP(v)
	if err != nil || !ip.Is4() {
		return "", bad("public_ip", "an IPv4 address")
	}
	return ip.String(), nil
}

// Create adds a node and returns the bundle to set it up with, once.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in Input) (*Node, *Bundle, error) {
	if err := admin(p); err != nil {
		return nil, nil, err
	}
	name, err := cleanName(in.Name)
	if err != nil {
		return nil, nil, err
	}
	def := DefaultPort
	if in.Outbound {
		def = DefaultReversePort
	}
	_, addr, err := splitAddressPort(in.Address, def)
	if err != nil {
		return nil, nil, err
	}
	pub, err := s.checkPublicIP(in.PublicIP)
	if err != nil {
		return nil, nil, err
	}
	group, maxAcc, err := checkGroup(in)
	if err != nil {
		return nil, nil, err
	}
	if n, err := s.db.CountNodes(ctx); err != nil {
		return nil, nil, err
	} else if n >= MaxNodes {
		return nil, nil, apperr.NewConflict("limit_reached", "at most 20 nodes")
	}
	ca, _, err := s.pki(ctx)
	if err != nil {
		return nil, nil, err
	}
	n := &store.Node{ID: "n" + strings.ToLower(ids.New())[16:], Name: name, Address: addr, PublicIP: pub, Outbound: in.Outbound, Group: group, MaxAccounts: maxAcc}
	b, err := s.bundle(ca, n)
	if err != nil {
		return nil, nil, err
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertNode(ctx, tx, n); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return apperr.NewConflict("name_taken", "a node with this name exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "node.create", n.ID, map[string]any{"name": name, "address": addr, "public_ip": pub, "outbound": in.Outbound, "group": group, "max_accounts": maxAcc}))
	})
	if err != nil {
		return nil, nil, err
	}
	s.touch()
	v, err := s.view(ctx, *n)
	return &v, b, err
}

// Reissue makes a new certificate and key for a node (a lost bundle, a changed address, a certificate near its end) and returns them once.
func (s *Service) Reissue(ctx context.Context, c auth.Client, p *auth.Principal, id string) (*Bundle, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	ca, _, err := s.pki(ctx)
	if err != nil {
		return nil, err
	}
	b, err := s.bundle(ca, n)
	if err != nil {
		return nil, err
	}
	if err := s.audit.Record(ctx, event(c, p, "node.reissue", n.ID, map[string]any{"name": n.Name})); err != nil {
		return nil, err
	}
	return b, nil
}

// Update changes a node's name, address and public IP. A new host needs a new certificate (Reissue).
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in Input) (*Node, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	name, err := cleanName(in.Name)
	if err != nil {
		return nil, err
	}
	def := DefaultPort
	if n.Outbound {
		def = DefaultReversePort
	}
	_, addr, err := splitAddressPort(in.Address, def)
	if err != nil {
		return nil, err
	}
	pub, err := s.checkPublicIP(in.PublicIP)
	if err != nil {
		return nil, err
	}
	group, maxAcc, err := checkGroup(in)
	if err != nil {
		return nil, err
	}
	n.Name, n.Address, n.PublicIP, n.Group, n.MaxAccounts = name, addr, pub, group, maxAcc
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpdateNode(ctx, tx, n); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return apperr.NewConflict("name_taken", "a node with this name exists")
			}
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "node.update", n.ID, map[string]any{"name": name, "address": addr, "public_ip": pub, "group": group, "max_accounts": maxAcc}))
	})
	if err != nil {
		return nil, err
	}
	s.drop(id)
	v, err := s.view(ctx, *n)
	return &v, err
}

// Delete removes a node that no account is on.
func (s *Service) Delete(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return err
	}
	if cnt, err := s.db.AccountsOnNode(ctx, id); err != nil {
		return err
	} else if cnt > 0 {
		return apperr.NewConflict("in_use", fmt.Sprintf("%d account(s) live on this node", cnt))
	}
	if err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteNode(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "node.delete", id, map[string]any{"name": n.Name}))
	}); err != nil {
		return err
	}
	s.drop(id)
	s.touch()
	return nil
}

// List returns the nodes.
func (s *Service) List(ctx context.Context, p *auth.Principal) ([]Node, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	ns, err := s.db.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(ns))
	for _, n := range ns {
		v, err := s.view(ctx, n)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) touch() {
	s.mu.Lock()
	s.active.at = time.Time{}
	s.mu.Unlock()
}

func (s *Service) drop(id string) {
	s.mu.Lock()
	if c, ok := s.conns[id]; ok {
		_ = c.cc.Close()
		delete(s.conns, id)
	}
	s.mu.Unlock()
}

// Close closes the connections to the nodes.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.conns {
		_ = c.cc.Close()
		delete(s.conns, id)
	}
	return nil
}

// Active tells whether there is a node at all (looked at every few seconds, not on every call).
func (s *Service) Active(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Now().Sub(s.active.at) < 5*time.Second {
		return s.active.v
	}
	n, err := s.db.CountNodes(ctx)
	if err != nil {
		return true // cannot tell: assume there are, which only makes the router stricter
	}
	s.active.at, s.active.v = s.Now(), n > 0
	return s.active.v
}

// NodeOf is the node an account lives on.
func (s *Service) NodeOf(ctx context.Context, username string) (string, bool, error) {
	a, err := s.db.AccountByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return a.NodeID, true, nil
}

// Conn is the connection to a node.
func (s *Service) Conn(ctx context.Context, id string) (grpc.ClientConnInterface, error) {
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("there is no node %s", id)
	}
	ca, client, err := s.pki(ctx)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(n.Address + "|" + strconv.FormatBool(n.Outbound) + "|" + client.Cert + "|" + ca.Cert))
	sig := hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if c, ok := s.conns[id]; ok {
		if c.sig == sig {
			return c.cc, nil
		}
		_ = c.cc.Close()
		delete(s.conns, id)
	}
	if n.Outbound { // it dials us: the client takes the connections it makes
		cc, err := s.reverseConn(id)
		if err != nil {
			return nil, err
		}
		s.conns[id] = &conn{cc: cc, sig: sig}
		return cc, nil
	}
	host, _, _ := net.SplitHostPort(n.Address)
	cfg, err := ClientTLS(ca, client, host)
	if err != nil {
		return nil, err
	}
	cc, err := grpc.NewClient(n.Address, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		return nil, err
	}
	s.conns[id] = &conn{cc: cc, sig: sig}
	return cc, nil
}

// Router is the agent client the panel uses when there may be nodes: it sends each call where it belongs. local is the connection to this server's agent.
func (s *Service) Router(local grpc.ClientConnInterface) *Router {
	return &Router{Local: local, Active: s.Active, NodeOf: s.NodeOf, Conn: s.Conn}
}

// Check asks a node who it is and records what it answered.
func (s *Service) Check(ctx context.Context, n store.Node) {
	cc, err := s.Conn(ctx, n.ID)
	status, detail, version, host := store.NodeOffline, "", "", ""
	var seen *time.Time
	if err == nil {
		cctx, cancel := context.WithTimeout(ctx, pingTimeout)
		var r *agentv1.PingResponse
		var pr peer.Peer
		r, err = agentv1.NewAgentServiceClient(cc).Ping(cctx, &agentv1.PingRequest{}, grpc.Peer(&pr))
		cancel()
		if err == nil {
			s.seenCert(n.ID, &pr)
			t := s.Now().UTC()
			seen, version, host, status = &t, r.GetVersion(), r.GetHostname(), store.NodeOnline
			if s.Version != "" && version != s.Version {
				status, detail = store.NodeRefused, fmt.Sprintf("the node runs %s and the panel %s: update the node", version, s.Version)
			}
		}
	}
	if err != nil {
		detail = err.Error()
		if len(detail) > 300 {
			detail = detail[:300]
		}
	}
	if err := s.db.SetNodeHealth(ctx, n.ID, status, detail, version, host, seen); err != nil && s.Log != nil {
		s.Log.Warn("node health", "node", n.ID, "err", err)
	}
}

// CheckAll looks at every node; Admin may call it from a button, and a job does it every minute.
func (s *Service) CheckAll(ctx context.Context) error {
	ns, err := s.db.Nodes(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, n := range ns {
		wg.Add(1)
		go func() { defer wg.Done(); s.Check(ctx, n) }()
	}
	wg.Wait()
	return nil
}

// CheckOne looks at one node now.
func (s *Service) CheckOne(ctx context.Context, p *auth.Principal, id string) (*Node, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	s.Check(ctx, *n)
	n, err = s.db.NodeByID(ctx, id)
	if err != nil {
		return nil, err
	}
	v, err := s.view(ctx, *n)
	return &v, err
}

// Online tells whether a node answered at its last look (an account is placed on a node that does).
func (s *Service) Online(ctx context.Context, id string) (bool, error) {
	n, err := s.db.NodeByID(ctx, id)
	if err != nil {
		return false, err
	}
	return n.Status == store.NodeOnline, nil
}

// Pick is the node of a group a new account goes to: online, below its limit, with the fewest accounts; "" if none is.
func (s *Service) Pick(ctx context.Context, group string) (string, error) {
	id, err := s.db.PickNode(ctx, group)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return id, err
}

// Full tells whether a node has as many accounts as it takes.
func (s *Service) Full(ctx context.Context, id string) (bool, error) {
	n, err := s.db.NodeByID(ctx, id)
	if err != nil || n.MaxAccounts == 0 {
		return false, err
	}
	cnt, err := s.db.AccountsOnNode(ctx, id)
	return cnt >= n.MaxAccounts, err
}

// Exists tells whether there is such a node.
func (s *Service) Exists(ctx context.Context, id string) bool {
	_, err := s.db.NodeByID(ctx, id)
	return err == nil
}

// JobCheck looks at every node; it runs every minute.
const JobCheck = "nodes.check"

// RegisterJobs registers the health job.
func (s *Service) RegisterJobs(w *jobs.Worker) {
	w.Register(JobCheck, 1, func(ctx context.Context, _ *jobs.Job, _ jobs.Reporter) (any, error) { return nil, s.CheckAll(ctx) })
	s.RegisterRenew(w)
}

// Schedule runs the health job every minute.
func (s *Service) Schedule(sched *jobs.Scheduler) error {
	if err := sched.Every("* * * * *", JobCheck, struct{}{}); err != nil {
		return err
	}
	return sched.Every("17 3 * * *", JobRenew, struct{}{})
}
