package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/messages"
)

// Bulk actions on accounts (RSL-ACC-07, ADR-0078).

func (s *Server) bulkAccounts(w http.ResponseWriter, r *http.Request) error {
	var in accounts.BulkInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Accounts.Bulk(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	failed := 0
	for _, x := range res {
		if !x.OK {
			failed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": res, "failed": failed})
	return nil
}

func (s *Server) messageAccounts(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		AccountIDs []string `json:"account_ids"`
		Subject    string   `json:"subject"`
		Body       string   `json:"body"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	job, n, skipped, err := s.Messages.SendToAccounts(r.Context(), client(r), principal(r), in.AccountIDs, messages.BroadcastInput{Subject: in.Subject, Body: in.Body})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": job, "recipients": n, "skipped": skipped})
	return nil
}
