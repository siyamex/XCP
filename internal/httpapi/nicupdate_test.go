package httpapi

import (
	"errors"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

func TestNicWords(t *testing.T) {
	s := &Server{}
	s.Log = slog.New(slog.DiscardHandler)
	for _, c := range []struct {
		res  zones.DDNSResult
		err  error
		want string
	}{
		{zones.DDNSResult{Changed: true, Addresses: []string{"192.0.2.1", "2001:db8::1"}}, nil, "good 192.0.2.1 2001:db8::1"},
		{zones.DDNSResult{Addresses: []string{"192.0.2.1"}}, nil, "nochg 192.0.2.1"},
		{zones.DDNSResult{}, auth.ErrUnauthenticated, "badauth"},
		{zones.DDNSResult{}, zones.ErrDDNSHostname, "nohost"},
		{zones.DDNSResult{}, apperr.ErrForbidden, "nohost"},
		{zones.DDNSResult{}, &auth.RateLimitedError{RetryAfter: 4 * time.Second}, "911"},
		{zones.DDNSResult{}, apperr.NewConflict("bad_status", "x"), "dnserr"},
		{zones.DDNSResult{}, &validate.Error{Field: "ip"}, "dnserr"},
		{zones.DDNSResult{}, errors.New("disk"), "911"},
	} {
		w := httptest.NewRecorder()
		if got := nicWord(w, c.res, c.err, s); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
	}
}
