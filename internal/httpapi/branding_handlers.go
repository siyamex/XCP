package httpapi

import (
	"encoding/base64"
	"net/http"
	"strconv"

	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/validate"
)

func (s *Server) publicBranding(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Branding.PublicFor(r.Context(), r.Host)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) myBranding(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Branding.Effective(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

// brandingAsset serves a logo, favicon or stylesheet. The URLs carry a
// version, so they may be cached for long.
func (s *Server) brandingAsset(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Branding.AssetOf(r.Context(), r.PathValue("owner"), r.PathValue("name"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", a.Type)
	w.Header().Set("Content-Length", strconv.Itoa(len(a.Data)))
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(a.Data)
	return nil
}

func (s *Server) getBrandingSettings(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Branding.Get(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putBrandingSettings(w http.ResponseWriter, r *http.Request) error {
	var in branding.Settings
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	v, err := s.Branding.Save(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) putBrandingImage(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Data string `json:"data"` // base64
	}
	if err := decodeJSONLimit(w, r, &in, 1<<20); err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(in.Data)
	if err != nil || len(data) == 0 {
		return &validate.Error{Field: "data", Code: validate.CodeFormat, Message: "the image, base64-encoded"}
	}
	v, err := s.Branding.SetImage(r.Context(), client(r), principal(r), r.PathValue("image"), data)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) deleteBrandingImage(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Branding.SetImage(r.Context(), client(r), principal(r), r.PathValue("image"), nil)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
