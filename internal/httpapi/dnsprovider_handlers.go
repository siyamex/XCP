package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/dnsprovider"
)

// External DNS providers and the zones kept at them (ADM-DNS-08, ADR-0107). Admin only; under /server so a staff
// login with the DNS area does not reach the tokens.

func (s *Server) listDNSProviders(w http.ResponseWriter, r *http.Request) error {
	items, err := s.DNSProviders.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "kinds": []string{dnsprovider.KindCloudflare, dnsprovider.KindRoute53}})
	return nil
}

func (s *Server) createDNSProvider(w http.ResponseWriter, r *http.Request) error {
	var in dnsprovider.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	p, err := s.DNSProviders.Create(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, p)
	return nil
}

func (s *Server) updateDNSProvider(w http.ResponseWriter, r *http.Request) error {
	var in dnsprovider.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	p, err := s.DNSProviders.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) deleteDNSProvider(w http.ResponseWriter, r *http.Request) error {
	if err := s.DNSProviders.Delete(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) testDNSProvider(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		APIToken string `json:"api_token"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.DNSProviders.Test(r.Context(), principal(r), r.PathValue("id"), in.APIToken)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) getZoneProvider(w http.ResponseWriter, r *http.Request) error {
	st, err := s.DNSProviders.ZoneStatus(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) putZoneProvider(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ProviderID string `json:"provider_id"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	st, err := s.DNSProviders.Assign(r.Context(), client(r), principal(r), r.PathValue("id"), in.ProviderID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}

func (s *Server) deleteZoneProvider(w http.ResponseWriter, r *http.Request) error {
	if err := s.DNSProviders.Detach(r.Context(), client(r), principal(r), r.PathValue("id"), r.URL.Query().Get("cleanup") == "true"); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) syncZoneProvider(w http.ResponseWriter, r *http.Request) error {
	st, err := s.DNSProviders.SyncNow(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, st)
	return nil
}
