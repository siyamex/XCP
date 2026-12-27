package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/ftp"
)

func (s *Server) ftpOverview(w http.ResponseWriter, r *http.Request) error {
	o, err := s.FTP.Overview(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, o)
	return nil
}

func (s *Server) createFTPAccount(w http.ResponseWriter, r *http.Request) error {
	var in ftp.Input
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.FTP.Create(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, l)
	return nil
}

func (s *Server) updateFTPAccount(w http.ResponseWriter, r *http.Request) error {
	var in ftp.Update
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	l, err := s.FTP.Update(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, l)
	return nil
}

func (s *Server) setFTPPassword(w http.ResponseWriter, r *http.Request) error {
	var in passwordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	jobID, err := s.FTP.SetPassword(r.Context(), client(r), principal(r), r.PathValue("id"), in.Password)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) deleteFTPAccount(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.FTP.Delete(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) ftpAnonymous(w http.ResponseWriter, r *http.Request) error {
	v, err := s.FTP.GetAnonymous(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) setFTPAnonymous(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.FTP.SetAnonymous(r.Context(), client(r), principal(r), r.PathValue("id"), in.Enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, v)
	return nil
}

func (s *Server) ftpAnonymousSetting(w http.ResponseWriter, r *http.Request) error {
	v, err := s.FTP.GetAnonymousSetting(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) setFTPAnonymousSetting(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Allowed bool `json:"allowed"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.FTP.SetAnonymousSetting(r.Context(), client(r), principal(r), in.Allowed)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) ftpFileZilla(w http.ResponseWriter, r *http.Request) error {
	name, data, err := s.FTP.FileZilla(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(data) //nolint:gosec // G705: an attachment of a non-HTML type (and nosniff)
	return nil
}
