package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/zones"
)

// The DNS cluster: secondary servers that pull the zones (ADM-DNS-06, ADR-0108). Admin only, under /server.

func (s *Server) getDNSCluster(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Zones.Cluster(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) addDNSSecondary(w http.ResponseWriter, r *http.Request) error {
	var in zones.SecondaryInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	c, err := s.Zones.AddSecondary(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, c)
	return nil
}

func (s *Server) updateDNSSecondary(w http.ResponseWriter, r *http.Request) error {
	var in zones.SecondaryInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	c, err := s.Zones.UpdateSecondary(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) deleteDNSSecondary(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Zones.DeleteSecondary(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}

func (s *Server) dnsSecondaryStatus(w http.ResponseWriter, r *http.Request) error {
	st, err := s.Zones.SecondaryStatus(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}
