package httpapi

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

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
