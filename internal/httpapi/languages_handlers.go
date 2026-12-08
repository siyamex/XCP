package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/languages"
)

// The language manager (ADM-UI-02, ADR-0091).

func (s *Server) publicLanguages(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Languages.Enabled(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) publicLanguageStrings(w http.ResponseWriter, r *http.Request) error {
	m, err := s.Languages.Strings(r.Context(), r.PathValue("code"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"code": r.PathValue("code"), "strings": m})
	return nil
}

func (s *Server) listLanguages(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Languages.List(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) getLanguage(w http.ResponseWriter, r *http.Request) error {
	l, err := s.Languages.Get(r.Context(), principal(r), r.PathValue("code"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) putLanguage(w http.ResponseWriter, r *http.Request) error {
	var in languages.Language
	if err := decodeJSONLimit(w, r, &in, 3<<20); err != nil {
		return err
	}
	in.Code = r.PathValue("code")
	l, err := s.Languages.Put(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, l)
	return nil
}

func (s *Server) deleteLanguage(w http.ResponseWriter, r *http.Request) error {
	if err := s.Languages.Delete(r.Context(), client(r), principal(r), r.PathValue("code")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
