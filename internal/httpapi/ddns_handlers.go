package httpapi

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/validate"
	"github.com/siyamex/XCP/internal/zones"
)

// Dynamic DNS (USR-DNS-06, ADR-0070).

func (s *Server) listDDNS(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Zones.ListDDNS(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) createDDNS(w http.ResponseWriter, r *http.Request) error {
	var in zones.DDNSNew
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	h, err := s.Zones.CreateDDNS(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store") // it holds a secret
	writeJSON(w, http.StatusCreated, h)
	return nil
}

func (s *Server) renewDDNS(w http.ResponseWriter, r *http.Request) error {
	h, err := s.Zones.RenewDDNSToken(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h)
	return nil
}

func (s *Server) changeDDNS(w http.ResponseWriter, r *http.Request) error {
	var in zones.DDNSChange
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	h, err := s.Zones.ChangeDDNS(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, h)
	return nil
}

func (s *Server) ddnsHistory(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Zones.DDNSHistory(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l})
	return nil
}

func (s *Server) deleteDDNS(w http.ResponseWriter, r *http.Request) error {
	if err := s.Zones.DeleteDDNS(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ddnsToken finds the token of an update: a bearer token, the password of
// HTTP Basic (how routers and update clients send it, whatever the user
// name), or the token parameter. It is never in the path, which the
// request log keeps.
func ddnsToken(r *http.Request) string {
	if t, ok := bearerToken(r); ok {
		return t
	}
	if h := r.Header.Get("Authorization"); len(h) > 6 && strings.EqualFold(h[:6], "Basic ") {
		if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[6:])); err == nil {
			if _, pass, ok := strings.Cut(string(b), ":"); ok {
				return pass
			}
		}
	}
	return r.URL.Query().Get("token")
}

// ddnsAddresses are the addresses an update asks for: ip, myip and ip6
// (each may list several, separated by commas), else the one it came from.
func ddnsAddresses(r *http.Request) []string {
	var out []string
	q := r.URL.Query()
	for _, k := range []string{"ip", "myip", "ip6"} {
		for _, a := range strings.Split(q.Get(k), ",") {
			if a = strings.TrimSpace(a); a != "" {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, client(r).IP)
	}
	return out
}

// ddnsUpdate is the address a router or a script calls. The answer is one
// line, "good <addresses>" or "nochg <addresses>", as update clients expect.
func (s *Server) ddnsUpdate(w http.ResponseWriter, r *http.Request) error {
	res, err := s.Zones.DDNSUpdate(r.Context(), client(r), ddnsToken(r), ddnsAddresses(r))
	if err != nil {
		return err
	}
	word := "nochg"
	if res.Changed {
		word = "good"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = fmt.Fprintf(w, "%s %s\n", word, strings.Join(res.Addresses, " "))
	return nil
}

// NicUpdatePath is where routers that speak the dyndns2 protocol send updates
// (ADR-0239). It is outside /api/v1 because they expect plain words, never JSON.
const NicUpdatePath = "/nic/update"

// nicUpdate answers a dyndns2 update: hostname and myip, the token as the
// password of HTTP Basic. Every answer is 200 with one dyndns2 word, since
// routers read the body, not the status.
func (s *Server) nicUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	host := strings.TrimSpace(strings.Split(r.URL.Query().Get("hostname"), ",")[0])
	res, err := s.Zones.DDNSUpdateFor(r.Context(), client(r), ddnsToken(r), host, ddnsAddresses(r))
	_, _ = fmt.Fprintln(w, nicWord(w, res, err, s)) //nolint:gosec // text/plain: a dyndns2 word and checked IP addresses
}

func nicWord(w http.ResponseWriter, res zones.DDNSResult, err error, s *Server) string {
	var rl *auth.RateLimitedError
	var conflict *apperr.Conflict
	var invalid *validate.Error
	switch {
	case err == nil && res.Changed:
		return "good " + strings.Join(res.Addresses, " ")
	case err == nil:
		return "nochg " + strings.Join(res.Addresses, " ")
	case errors.Is(err, auth.ErrUnauthenticated):
		return "badauth"
	case errors.Is(err, zones.ErrDDNSHostname), errors.Is(err, apperr.ErrForbidden):
		return "nohost"
	case errors.As(err, &rl):
		w.Header().Set("Retry-After", strconv.Itoa(int(rl.RetryAfter.Seconds())+1))
		return "911"
	case errors.As(err, &conflict), errors.As(err, &invalid):
		return "dnserr"
	default:
		s.Log.Error("nic update", "err", err)
		return "911"
	}
}
