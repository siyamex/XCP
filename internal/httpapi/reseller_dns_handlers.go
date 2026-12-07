package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/zones"
)

// A reseller's own zone template (RSL-DNS-03, ADR-0081).

func (s *Server) getResellerDNSTemplate(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Zones.ResellerTemplate(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putResellerDNSTemplate(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Records []zones.TemplateRecord `json:"records"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Zones.SetResellerTemplate(r.Context(), client(r), principal(r), in.Records)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
