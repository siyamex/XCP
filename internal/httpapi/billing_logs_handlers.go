package httpapi

import "net/http"

// The store's email log, gateway log and the customer's choice of emails (ADR-0214).

func (s *Server) listBillingEmails(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.Emails(r.Context(), principal(r), r.URL.Query().Get("to"), r.URL.Query().Get("status"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) resendBillingEmail(w http.ResponseWriter, r *http.Request) error {
	if err := s.Billing.ResendEmail(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listGatewayLog(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.GatewayLog(r.Context(), principal(r), r.URL.Query().Get("gateway"), r.URL.Query().Get("invoice"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) getMyMailPrefs(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Billing.MyMailPrefs(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putMyMailPrefs(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Off []string `json:"off"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Billing.SetMyMailPrefs(r.Context(), client(r), principal(r), in.Off)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
