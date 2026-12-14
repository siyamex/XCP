package httpapi

import "net/http"

// Calendars and contacts of an account's mailboxes (USR-MAIL-13, ADR-0111). Radicale is served at /cal/.

func (s *Server) calendarOverview(w http.ResponseWriter, r *http.Request) error {
	o, err := s.Calendar.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}
