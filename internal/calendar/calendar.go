// Package calendar gives mailboxes calendars and address books over CalDAV and CardDAV (USR-MAIL-13, ADR-0111).
// Radicale stores them, listening on 127.0.0.1 only. The panel is its front door: a client signs in at
// /cal/<address>/ with the mailbox's address and password, the panel checks them like Dovecot would, and passes
// the request on as that mailbox with a secret that only the panel and Radicale know.
package calendar

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/pwhash"
	"github.com/siyamex/XCP/internal/store"
)

// Feature switches calendars and contacts on in a feature list.
const Feature = "calendar"

// Prefix is where the service lives: /cal/<address>/...
const Prefix = "/cal/"

const (
	// DefaultUpstream is Radicale's address (a local one, set up by xcp-install).
	DefaultUpstream = "http://127.0.0.1:5232"
	// DefaultSecretFile holds the secret that Radicale's sign-in module accepts.
	DefaultSecretFile = "/etc/radicale/xcp-secret" //nolint:gosec // G101: a file path, not a credential
	verifyCache       = time.Minute
	maxBody           = 50 << 20
)

// readMethods are the methods a demo account may use.
var readMethods = []string{"OPTIONS", "GET", "HEAD", "PROPFIND", "REPORT"}

// allMethods are the methods of CalDAV and CardDAV that Radicale serves.
var allMethods = []string{"OPTIONS", "GET", "HEAD", "PROPFIND", "REPORT", "PROPPATCH", "MKCOL", "MKCALENDAR", "PUT", "DELETE", "MOVE"}

type cachedLogin struct {
	digest [32]byte
	hash   string
	until  time.Time
}

// Service is the front door to Radicale.
type Service struct {
	db         *store.DB
	plans      *plans.Service
	Log        *slog.Logger
	Now        func() time.Time
	SecretFile string
	Agent      agentrpc.Client // the node router: reaches the Radicale of a node (ADR-0163); nil: accounts on nodes have none
	proxy      *httputil.ReverseProxy
	ipLimit    *auth.Limiter
	userLimit  *auth.Limiter

	mu        sync.Mutex
	verify    map[string]cachedLogin
	dummyOnce sync.Once
	dummyHash string
}

// NewService returns the service, passing requests on to the Radicale at upstream (empty: the default).
func NewService(db *store.DB, pl *plans.Service, upstream string) *Service {
	if upstream == "" {
		upstream = DefaultUpstream
	}
	u, _ := url.Parse(upstream)
	s := &Service{
		db: db, plans: pl, Now: time.Now, SecretFile: DefaultSecretFile, verify: map[string]cachedLogin{},
		ipLimit: auth.NewLimiter(30, 10*time.Minute, 10*time.Minute), userLimit: auth.NewLimiter(10, 10*time.Minute, 15*time.Minute),
	}
	s.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			r.Out.Host = u.Host
			// Radicale lives under /cal as far as its answers are concerned (the links in them).
			r.Out.URL.Path = strings.TrimPrefix(r.In.URL.Path, strings.TrimSuffix(Prefix, "/"))
			r.Out.URL.RawPath = ""
			r.Out.Header.Set("X-Script-Name", strings.TrimSuffix(Prefix, "/"))
			r.Out.Header.Del("X-Forwarded-For")
		},
		Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, ResponseHeaderTimeout: 90 * time.Second, DisableKeepAlives: false, MaxIdleConns: 10},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if s.Log != nil {
				s.Log.Warn("calendar upstream", "err", err)
			}
			http.Error(w, "the calendar server is not running", http.StatusBadGateway)
		},
	}
	return s
}

// cleanPath refuses an address with a segment that climbs ("." or ".."), an encoded slash or backslash, or a control character:
// nothing is passed on to Radicale that could mean another place than it says.
func cleanPath(escaped string) bool {
	for _, seg := range strings.Split(escaped, "/") {
		low := strings.ToLower(seg)
		if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
			return false
		}
		d, err := url.PathUnescape(seg)
		if err != nil || d == "." || d == ".." || strings.ContainsAny(d, "\\\x00\r\n") {
			return false
		}
	}
	return true
}

func challenge(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Calendars and contacts", charset="UTF-8"`)
	http.Error(w, msg, status)
}

func peer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Service) dummy() string {
	s.dummyOnce.Do(func() { s.dummyHash = pwhash.Hash("a password nobody has, to spend the time of a check") })
	return s.dummyHash
}

func (s *Service) limiterFor(key string) *auth.Limiter {
	if strings.HasPrefix(key, "ip:") {
		return s.ipLimit
	}
	return s.userLimit
}

// checkLogin tells whether password is the mailbox's, remembering a good check for a minute (a client sends it with
// every request); a changed password is never taken for the old one.
func (s *Service) checkLogin(m *store.Mailbox, password string) bool {
	d := sha256.Sum256([]byte(password))
	s.mu.Lock()
	c, ok := s.verify[m.ID]
	s.mu.Unlock()
	if ok && c.hash == m.PasswordHash && s.Now().Before(c.until) && subtle.ConstantTimeCompare(c.digest[:], d[:]) == 1 {
		return true
	}
	if !pwhash.Check(m.PasswordHash, password) {
		return false
	}
	s.mu.Lock()
	if len(s.verify) > 5000 {
		s.verify = map[string]cachedLogin{}
	}
	s.verify[m.ID] = cachedLogin{digest: d, hash: m.PasswordHash, until: s.Now().Add(verifyCache)}
	s.mu.Unlock()
	return true
}

func (s *Service) secret() (string, error) {
	b, err := os.ReadFile(s.SecretFile)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", errors.New("the secret is empty")
	}
	return v, nil
}

// ServeHTTP serves /cal/<address>/.... The address in the path must be the one that signs in.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !cleanPath(r.URL.EscapedPath()) {
		http.Error(w, "that address is not valid", http.StatusBadRequest)
		return
	}
	rawSeg, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix), "/")
	seg := strings.ToLower(rawSeg)
	user, password, ok := r.BasicAuth()
	if !strings.HasPrefix(r.URL.Path, Prefix) || seg == "" || !ok {
		challenge(w, http.StatusUnauthorized, "sign in with the address and the password of your mailbox")
		return
	}
	user = strings.ToLower(strings.TrimSpace(user))
	ip := peer(r)
	for _, k := range []string{"ip:" + ip, "user:" + user} {
		if ok, wait := s.limiterFor(k).Allowed(k); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			http.Error(w, "too many failed sign-ins: wait a while", http.StatusTooManyRequests)
			return
		}
	}
	fail := func() {
		for _, k := range []string{"ip:" + ip, "user:" + user} {
			s.limiterFor(k).Fail(k)
		}
		challenge(w, http.StatusUnauthorized, "the address or the password is wrong")
	}
	local, domain, found := strings.Cut(user, "@")
	var m *store.Mailbox
	var accountID string
	if found && local != "" && domain != "" && !strings.ContainsAny(user, " /\\") {
		var err error
		if m, accountID, err = s.db.MailboxByAddress(ctx, local, domain); err != nil {
			m = nil
		}
	}
	if m == nil {
		pwhash.Check(s.dummy(), password) // the same time as for a real mailbox
		fail()
		return
	}
	if !s.checkLogin(m, password) {
		fail()
		return
	}
	s.limiterFor("user:" + user).Reset("user:" + user)
	if user != seg {
		http.Error(w, "this address belongs to another mailbox", http.StatusForbidden)
		return
	}
	a, err := s.db.AccountByID(ctx, accountID)
	if err != nil || !m.CanLogin || a.Status != store.AccountActive {
		http.Error(w, "this mailbox may not sign in", http.StatusForbidden)
		return
	}
	if _, feats, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID); err != nil || !slices.Contains(feats, Feature) {
		http.Error(w, "calendars and contacts are not part of this account's package", http.StatusForbidden)
		return
	}
	if !slices.Contains(allMethods, r.Method) {
		w.Header().Set("Allow", strings.Join(allMethods, ", "))
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.Demo && !slices.Contains(readMethods, r.Method) { // a demo account changes nothing (ADR-0102)
		http.Error(w, "this account is a read-only demo", http.StatusForbidden)
		return
	}
	if a.NodeID != "" { // the mailbox and its calendars are on the node (ADR-0163)
		s.serveOnNode(w, r, a, user)
		return
	}
	secret, err := s.secret()
	if err != nil {
		if s.Log != nil {
			s.Log.Warn("calendar secret", "err", err)
		}
		http.Error(w, "the calendar server is not set up", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	// What Radicale gets is the mailbox and the secret: nothing of the customer's own sign-in goes on.
	r.SetBasicAuth(user, secret)
	r.Header.Del("Cookie")
	s.proxy.ServeHTTP(w, r)
}

// serveOnNode passes the request to the Radicale of the account's node through its agent, as the mailbox the panel just signed in; the agent adds
// Radicale's secret there (ADR-0163). Nothing of the customer's sign-in goes on.
func (s *Service) serveOnNode(w http.ResponseWriter, r *http.Request, a *store.Account, mailbox string) {
	if s.Agent == nil {
		http.Error(w, "the calendar server is not set up", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	p := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", "radicale"
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, strings.TrimSuffix(Prefix, "/"))
			pr.Out.URL.RawPath = ""
		},
		Transport: &agentrpc.TunnelTransport{Agent: s.Agent, Username: a.Username, Target: agentrpc.TunnelCalendar, Mailbox: mailbox},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if s.Log != nil {
				s.Log.Warn("calendar on a node", "node", a.NodeID, "err", err)
			}
			http.Error(w, "the calendar server of the node did not answer", http.StatusBadGateway)
		},
	}
	p.ServeHTTP(w, r.WithContext(store.WithNode(r.Context(), a.NodeID)))
}
