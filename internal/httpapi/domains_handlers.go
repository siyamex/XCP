package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/domains"
)

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Domains.List(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) addDomain(w http.ResponseWriter, r *http.Request) error {
	var in domains.AddInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	d, err := s.Domains.Add(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, d) // configured by the job in d.job_id
	return nil
}

func (s *Server) domainVerification(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Domains.Verification(r.Context(), principal(r), r.PathValue("id"), r.URL.Query().Get("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) updateDomain(w http.ResponseWriter, r *http.Request) error {
	var in domains.UpdateInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	d, err := s.Domains.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, d)
	return nil
}

func (s *Server) deleteDomain(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Domains.Delete(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) listRedirects(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Domains.ListRedirects(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) addRedirect(w http.ResponseWriter, r *http.Request) error {
	var in domains.RedirectInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	rd, err := s.Domains.AddRedirect(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, rd)
	return nil
}

func (s *Server) getWebSettings(w http.ResponseWriter, r *http.Request) error {
	ws, err := s.Domains.WebSettings(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ws)
	return nil
}

func (s *Server) putWebSettings(w http.ResponseWriter, r *http.Request) error {
	var in agent.WebOptions
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ws, err := s.Domains.SetWebSettings(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, ws)
	return nil
}

func (s *Server) getDomainPHP(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Domains.PHPSettings(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putDomainPHP(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version string            `json:"version"`
		Ini     map[string]string `json:"ini"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Domains.SetPHPSettings(r.Context(), client(r), principal(r), r.PathValue("id"), in.Version, in.Ini)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) putProtectedDirs(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Dirs []domains.ProtectedInput `json:"dirs"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ws, err := s.Domains.SetProtectedDirs(r.Context(), client(r), principal(r), r.PathValue("id"), in.Dirs)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, ws)
	return nil
}

func (s *Server) deleteRedirect(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Domains.DeleteRedirect(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) putMaintenance(w http.ResponseWriter, r *http.Request) error {
	var in agent.Maintenance
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ws, err := s.Domains.SetMaintenance(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, ws)
	return nil
}

func (s *Server) putDomainEnv(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Vars []agent.EnvVar `json:"vars"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ws, err := s.Domains.SetEnv(r.Context(), client(r), principal(r), r.PathValue("id"), in.Vars)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, ws)
	return nil
}

// A customer's own Apache directives for a domain (USR-DOM-10, ADR-0087).

func (s *Server) getUserDirectives(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Domains.UserDirectives(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putUserDirectives(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Content string `json:"content"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Domains.SetUserDirectives(r.Context(), client(r), principal(r), r.PathValue("id"), in.Content)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// putPreview turns a domain's temporary preview name on or off (USR-DOM-08).
func (s *Server) putPreview(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	ws, err := s.Domains.SetPreview(r.Context(), client(r), principal(r), r.PathValue("id"), in.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, ws)
	return nil
}

// PHP extensions of an account (USR-WEB-03, ADR-0100).

func (s *Server) getPHPExtensions(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Domains.PHPExtensions(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putPHPExtensions(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enable  []string `json:"enable"`
		Disable []string `json:"disable"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Domains.SetPHPExtensions(r.Context(), client(r), principal(r), r.PathValue("id"), in.Enable, in.Disable)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
