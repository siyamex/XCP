package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/serversettings"
	"github.com/siyamex/XCP/internal/ssl"
)

// SSL storage (ADM-SSL-03) and the websites' TLS settings (ADM-SSL-04).

func (s *Server) listStoredCerts(w http.ResponseWriter, r *http.Request) error {
	items, err := s.SSL.StoredCerts(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) storeCert(w http.ResponseWriter, r *http.Request) error {
	var in ssl.StoreInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.SSL.StoreCert(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) deleteStoredCert(w http.ResponseWriter, r *http.Request) error {
	if err := s.SSL.DeleteStoredCert(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) installStoredCert(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		DomainIDs []string `json:"domain_ids"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.SSL.InstallStored(r.Context(), client(r), principal(r), r.PathValue("id"), in.DomainIDs)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getTLS(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetTLS(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putTLS(w http.ResponseWriter, r *http.Request) error {
	var in serversettings.TLS
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetTLS(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// getMySQL returns the MariaDB server settings (ADM-DB-01).
func (s *Server) getMySQL(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Settings.GetMySQL(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putMySQL(w http.ResponseWriter, r *http.Request) error {
	var in serversettings.MySQLSettings
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Settings.SetMySQL(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
