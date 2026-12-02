package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/transfer"
)

// Transfers from other servers over SSH (ADM-MIG-04, ADR-0063).

func (s *Server) listTransferSources(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Transfers.Sources(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) addTransferSource(w http.ResponseWriter, r *http.Request) error {
	var in transfer.SourceInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Transfers.AddSource(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, v)
	return nil
}

func (s *Server) deleteTransferSource(w http.ResponseWriter, r *http.Request) error {
	if err := s.Transfers.DeleteSource(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) testTransferSource(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Transfers.Test(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) forgetTransferHostKey(w http.ResponseWriter, r *http.Request) error {
	if err := s.Transfers.ForgetHostKey(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listTransfers(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Transfers.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) startTransfers(w http.ResponseWriter, r *http.Request) error {
	var in transfer.StartInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	items, err := s.Transfers.Start(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"items": items})
	return nil
}
