package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/ips"
)

func (s *Server) listServerIPs(w http.ResponseWriter, r *http.Request) error {
	o, err := s.IPs.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) addServerIP(w http.ResponseWriter, r *http.Request) error {
	var in ips.AddInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ip, err := s.IPs.Add(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, ip)
	return nil
}

func (s *Server) removeServerIP(w http.ResponseWriter, r *http.Request) error {
	if err := s.IPs.Remove(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) assignAccountIPs(w http.ResponseWriter, r *http.Request) error {
	var in ips.AssignInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.IPs.Assign(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// delegateServerIP gives an address to a reseller or takes it back (ADM-RSL-04).
func (s *Server) delegateServerIP(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ResellerID string `json:"reseller_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.IPs.Delegate(r.Context(), client(r), principal(r), r.PathValue("id"), in.ResellerID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// setMainIPs chooses a reseller's shared addresses (RSL-IP-02).
func (s *Server) setMainIPs(w http.ResponseWriter, r *http.Request) error {
	var in ips.MainInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.IPs.SetMain(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
