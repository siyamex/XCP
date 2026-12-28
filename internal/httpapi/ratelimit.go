package httpapi

import (
	"net/http"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/auth"
)

// ---- a limit on API requests, per signed-in login or per address (ADR-0221) ----

// bucket is a token bucket: it holds up to burst requests and refills at rate a second.
type bucket struct {
	tokens float64
	at     time.Time
}

// rateLimiter keeps one bucket per key.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	burst   float64
	rate    float64
	now     func() time.Time
}

func newRateLimiter(burst, perSecond float64) *rateLimiter {
	return &rateLimiter{buckets: map[string]*bucket{}, burst: burst, rate: perSecond, now: time.Now}
}

// maxBuckets bounds memory under requests from very many addresses; past it, full buckets are dropped.
const maxBuckets = 100_000

// take spends one request of key; when there is none, it says how long until there is.
func (l *rateLimiter) take(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxBuckets {
			for k, x := range l.buckets {
				if x.tokens+now.Sub(x.at).Seconds()*l.rate >= l.burst {
					delete(l.buckets, k)
				}
			}
		}
		b = &bucket{tokens: l.burst, at: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
	b.at = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	}
	b.tokens--
	return true, 0
}

// Signed-in people and API tokens get 600 requests at once and 20 a second after; a public address 300 and 5 a second.
var (
	loginLimit  = struct{ burst, rate float64 }{600, 20}
	publicLimit = struct{ burst, rate float64 }{300, 5}
)

// throttle refuses a request over its key's limit with 429 and Retry-After.
func (s *Server) throttle(r *http.Request) error {
	l, key := s.publicRate, "ip:"+client(r).IP
	if p, ok := r.Context().Value(keyPrincipal).(*auth.Principal); ok && p != nil && p.Login != nil {
		l, key = s.loginRate, "login:"+p.Login.ID
	}
	if ok, wait := l.take(key); !ok {
		return &auth.RateLimitedError{RetryAfter: wait}
	}
	return nil
}
