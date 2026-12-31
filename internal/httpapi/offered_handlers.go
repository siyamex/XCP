package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/offered"
)

// Free subdomains below the provider's own domains (ADR-0261).

func (s *Server) searchSubdomain(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Offered.Search(r.Context(), client(r), r.URL.Query().Get("name"))
	return reply(w, map[string][]offered.Name{"items": l}, err)
}

func (s *Server) listOfferedDomains(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Offered.Domains(r.Context())
	return reply(w, map[string][]string{"items": l}, err)
}

func (s *Server) getOfferedDomains(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Offered.Overview(r.Context())
	return reply(w, o, err)
}

func (s *Server) putOfferedDomains(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Domains []string `json:"domains"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	o, err := s.Offered.Save(r.Context(), client(r), principal(r), in.Domains)
	return reply(w, o, err)
}
