package httpapi

import (
	"net/http"
	"strconv"
	"time"
)

func (s *Server) bandwidth(w http.ResponseWriter, r *http.Request) error {
	b, err := s.Stats.Bandwidth(r.Context(), principal(r), r.PathValue("id"), r.URL.Query().Get("month"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, b)
	return nil
}

func (s *Server) tailLog(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	lines := 100
	if v := q.Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			n = -1 // refused by the service with the field's message
		}
		lines = n
	}
	l, err := s.Stats.Tail(r.Context(), principal(r), r.PathValue("id"), r.PathValue("kind"), lines, q.Get("q"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string][]string{"lines": l})
	return nil
}

func (s *Server) downloadLog(w http.ResponseWriter, r *http.Request) error {
	kind := r.PathValue("kind")
	start := func() {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+kind+`.log"`)
		w.Header().Set("Cache-Control", "no-store")
		// Big logs take longer than the server's usual write timeout.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.WriteHeader(http.StatusOK)
	}
	return s.Stats.Download(r.Context(), principal(r), r.PathValue("id"), kind, start, w)
}

// visitorReport serves GoAccess's HTML report (USR-STAT-02, ADR-0049). It
// has scripts of its own and shows what visitors sent (URLs, agents), so it
// is sandboxed: an opaque origin without the panel's cookies, no network,
// and it may only be shown in the panel's own frame.
func (s *Server) visitorReport(w http.ResponseWriter, r *http.Request) error {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil {
		days = 7
	}
	html, at, err := s.Stats.VisitorReport(r.Context(), principal(r), r.PathValue("id"), r.URL.Query().Get("domain"), days, r.URL.Query().Get("fresh") == "1")
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; img-src data:; font-src data:; frame-ancestors 'self'; form-action 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Last-Modified", at.UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(html) //nolint:gosec // G705: GoAccess's page, served sandboxed (see the CSP above)
	return nil
}
