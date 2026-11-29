package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/api"
	"github.com/siyamex/XCP/internal/audit"
)

// openAPI serves the API description for the API explorer (ADM-DEV-04).
// It is the same file as in the source; no secret is in it.
func (s *Server) openAPI(w http.ResponseWriter, _ *http.Request) error {
	b, err := api.JSON()
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
	return nil
}

// auditLog lists the audit log, newest first (ADM-DEV-04).
func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := s.Audit.List(r.Context(), audit.Filter{
		Action: q.Get("action"), AccountID: q.Get("account_id"), Actor: q.Get("actor"), Result: q.Get("result"), Before: before, Limit: limit,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// auditVerify recomputes the audit log's hash chain.
func (s *Server) auditVerify(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Audit.Verify(r.Context())
	out := map[string]any{"entries": n, "ok": err == nil}
	if errors.Is(err, audit.ErrChainBroken) {
		out["error"] = err.Error()
	} else if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
