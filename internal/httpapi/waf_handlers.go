package httpapi

import (
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/internal/waf"
)

// The web application firewall (ADM-SEC-04, USR-WEB-10, ADR-0064).

func (s *Server) getWAF(w http.ResponseWriter, r *http.Request) error {
	v, err := s.WAF.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) setWAF(w http.ResponseWriter, r *http.Request) error {
	var in waf.SetInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.WAF.Set(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) accountWAFLog(w http.ResponseWriter, r *http.Request) error {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.WAF.Log(r.Context(), principal(r), r.PathValue("id"), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) serverWAFLog(w http.ResponseWriter, r *http.Request) error {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.WAF.Log(r.Context(), principal(r), "", limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
