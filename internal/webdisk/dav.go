package webdisk

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/webdav"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/pwhash"
	"github.com/siyamex/XCP/internal/store"
)

// Prefix is where WebDAV is served: /dav/<login>/<path>.
const Prefix = "/dav/"

const (
	maxUploadBytes = 8 << 30 // one upload; the account's disk quota still applies
	verifyCache    = time.Minute
	touchEvery     = 5 * time.Minute
	maxLocks       = 2000
)

var writeMethods = []string{"PUT", "DELETE", "MKCOL", "COPY", "MOVE", "PROPPATCH", "LOCK"}

var allMethods = []string{"OPTIONS", "GET", "HEAD", "PROPFIND", "PROPPATCH", "MKCOL", "PUT", "DELETE", "COPY", "MOVE", "LOCK", "UNLOCK"}

type cachedLogin struct {
	digest [32]byte
	hash   string
	until  time.Time
}

// davState is the memory of the WebDAV side: who failed, what was verified lately, the locks of open files.
type davState struct {
	Log       *slog.Logger
	Now       func() time.Time
	ipLimit   *auth.Limiter
	userLimit *auth.Limiter

	mu      sync.Mutex
	locks   map[string]webdav.LockSystem
	verify  map[string]cachedLogin
	touched map[string]time.Time

	dummyOnce sync.Once
	dummyHash string
}

func (s *Service) initDAV() {
	s.Now = time.Now
	s.ipLimit = auth.NewLimiter(30, 10*time.Minute, 10*time.Minute)
	s.userLimit = auth.NewLimiter(10, 10*time.Minute, 15*time.Minute)
	s.locks = map[string]webdav.LockSystem{}
	s.verify = map[string]cachedLogin{}
	s.touched = map[string]time.Time{}
}

func (s *Service) dummy() string {
	s.dummyOnce.Do(func() { s.dummyHash = pwhash.Hash("a password nobody has, to spend the time of a check") })
	return s.dummyHash
}

func peer(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func challenge(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Web Disk", charset="UTF-8"`)
	http.Error(w, msg, status)
}

// checkPassword tells whether password is the user's. A check that succeeded is remembered for a minute (a client sends the
// password with every request, and a check is slow by design); a changed password is never taken for the old one.
func (s *Service) checkLogin(u *store.WebdiskUser, password string) bool {
	d := sha256.Sum256([]byte(password))
	s.mu.Lock()
	c, ok := s.verify[u.ID]
	s.mu.Unlock()
	if ok && c.hash == u.PasswordHash && s.Now().Before(c.until) && subtle.ConstantTimeCompare(c.digest[:], d[:]) == 1 {
		return true
	}
	if !pwhash.Check(u.PasswordHash, password) {
		return false
	}
	s.mu.Lock()
	if len(s.verify) > 5000 {
		s.verify = map[string]cachedLogin{}
	}
	s.verify[u.ID] = cachedLogin{digest: d, hash: u.PasswordHash, until: s.Now().Add(verifyCache)}
	s.mu.Unlock()
	return true
}

func (s *Service) lockSystem(id string) webdav.LockSystem {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.locks) > maxLocks {
		s.locks = map[string]webdav.LockSystem{}
	}
	ls, ok := s.locks[id]
	if !ok {
		ls = webdav.NewMemLS()
		s.locks[id] = ls
	}
	return ls
}

func (s *Service) touch(id string) {
	now := s.Now()
	s.mu.Lock()
	last := s.touched[id]
	if now.Sub(last) < touchEvery {
		s.mu.Unlock()
		return
	}
	s.touched[id] = now
	s.mu.Unlock()
	_ = s.db.TouchWebdiskUser(context.Background(), id, now)
}

// ServeHTTP serves WebDAV at /dav/<login>/. The login in the address must be the one that signs in, so a
// client cannot reach a folder through another login's address.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rawSeg, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix), "/")
	seg := strings.ToLower(rawSeg)
	if !strings.HasPrefix(r.URL.Path, Prefix) || seg == "" {
		challenge(w, http.StatusUnauthorized, "sign in with your Web Disk login")
		return
	}
	user, password, ok := r.BasicAuth()
	if !ok {
		challenge(w, http.StatusUnauthorized, "sign in with your Web Disk login")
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
		challenge(w, http.StatusUnauthorized, "the login or the password is wrong")
	}
	acctName, name, found := strings.Cut(user, ".")
	var u *store.WebdiskUser
	if found {
		var err error
		if u, err = s.db.WebdiskUserByLogin(ctx, acctName, name); err != nil {
			u = nil
		}
	}
	if u == nil {
		pwhash.Check(s.dummy(), password) // the same time as for a real login
		fail()
		return
	}
	if !s.checkLogin(u, password) {
		fail()
		return
	}
	s.limiterFor("user:" + user).Reset("user:" + user)
	if user != seg {
		http.Error(w, "this address belongs to another login", http.StatusForbidden)
		return
	}
	a, err := s.db.AccountByID(ctx, u.AccountID)
	if err != nil || !u.Enabled || a.Status != store.AccountActive || a.NodeID != "" { // an account on a node has its files there (ADR-0119)
		http.Error(w, "this Web Disk login is switched off", http.StatusForbidden)
		return
	}
	if _, feats, err := s.plans.EntitlementsOf(ctx, a.PackageID, a.ID); err != nil || !slices.Contains(feats, Feature) {
		http.Error(w, "Web Disk is not part of this account's package", http.StatusForbidden)
		return
	}
	if !slices.Contains(allMethods, r.Method) {
		w.Header().Set("Allow", strings.Join(allMethods, ", "))
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	readOnly := u.ReadOnly || a.Demo // a demo account changes nothing (ADR-0102)
	if readOnly && slices.Contains(writeMethods, r.Method) {
		http.Error(w, "this login is read-only", http.StatusForbidden)
		return
	}
	if r.Method == "PROPFIND" {
		switch r.Header.Get("Depth") {
		case "":
			r.Header.Set("Depth", "1")
		case "infinity":
			http.Error(w, "a listing of everything below a folder at once is not offered: ask for one level (Depth: 1)", http.StatusForbidden)
			return
		}
	}
	s.touch(u.ID)
	if r.Method == "PUT" {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	}
	actor := "webdisk:" + u.ID
	h := &webdav.Handler{
		Prefix:     strings.TrimSuffix(Prefix, "/") + "/" + rawSeg, // as the client wrote it
		FileSystem: &dfs{files: s.files, acct: s.files.ForAccount(a, actor), client: auth.Client{IP: ip, UserAgent: r.UserAgent()}, root: u.Folder, readOnly: readOnly, maxBytes: maxUploadBytes},
		LockSystem: s.lockSystem(u.ID),
		Logger: func(r *http.Request, err error) {
			if err != nil && s.Log != nil {
				s.Log.Debug("webdisk", "method", r.Method, "login", seg, "err", err)
			}
		},
	}
	h.ServeHTTP(w, r)
}

func (s *Service) limiterFor(key string) *auth.Limiter {
	if strings.HasPrefix(key, "ip:") {
		return s.ipLimit
	}
	return s.userLimit
}
