package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/plans"
)

func (s *Server) listFeatures(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]any{"items": plans.Catalog})
	return nil
}

func (s *Server) listFeatureLists(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Plans.ListFeatureLists(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) getFeatureList(w http.ResponseWriter, r *http.Request) error {
	f, err := s.Plans.GetFeatureList(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, f)
	return nil
}

func (s *Server) saveFeatureList(w http.ResponseWriter, r *http.Request, id string, status int) error {
	var in plans.FeatureListInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	f, err := s.Plans.SaveFeatureList(r.Context(), client(r), principal(r), id, in)
	if err != nil {
		return err
	}
	writeJSON(w, status, f)
	return nil
}

func (s *Server) createFeatureList(w http.ResponseWriter, r *http.Request) error {
	return s.saveFeatureList(w, r, "", http.StatusCreated)
}

func (s *Server) updateFeatureList(w http.ResponseWriter, r *http.Request) error {
	return s.saveFeatureList(w, r, r.PathValue("id"), http.StatusOK)
}

func (s *Server) deleteFeatureList(w http.ResponseWriter, r *http.Request) error {
	if err := s.Plans.DeleteFeatureList(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listPackages(w http.ResponseWriter, r *http.Request) error {
	var items []plans.Package
	var err error
	if o := r.URL.Query().Get("owner"); o != "" {
		items, err = s.Plans.ListPackagesOf(r.Context(), principal(r), o)
	} else {
		items, err = s.Plans.ListPackages(r.Context(), principal(r))
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) getPackage(w http.ResponseWriter, r *http.Request) error {
	p, err := s.Plans.GetPackage(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, p)
	return nil
}

func (s *Server) savePackage(w http.ResponseWriter, r *http.Request, id string, status int) error {
	var in plans.PackageInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	p, err := s.Plans.SavePackage(r.Context(), client(r), principal(r), id, in)
	if err != nil {
		return err
	}
	writeJSON(w, status, p)
	return nil
}

func (s *Server) createPackage(w http.ResponseWriter, r *http.Request) error {
	return s.savePackage(w, r, "", http.StatusCreated)
}

func (s *Server) updatePackage(w http.ResponseWriter, r *http.Request) error {
	return s.savePackage(w, r, r.PathValue("id"), http.StatusOK)
}

func (s *Server) deletePackage(w http.ResponseWriter, r *http.Request) error {
	if err := s.Plans.DeletePackage(r.Context(), client(r), principal(r), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Import and export of packages as JSON (ADM-PKG-04, ADR-0074).

func (s *Server) exportPackages(w http.ResponseWriter, r *http.Request) error {
	b, err := s.Plans.Export(r.Context(), principal(r))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", `attachment; filename="xcp-packages.json"`)
	writeJSON(w, http.StatusOK, b)
	return nil
}

func (s *Server) importPackages(w http.ResponseWriter, r *http.Request) error {
	var b plans.Bundle
	if err := decodeJSON(w, r, &b); err != nil {
		return err
	}
	q := r.URL.Query()
	res, err := s.Plans.Import(r.Context(), client(r), principal(r), b, plans.ImportOptions{
		DryRun: q.Get("dry_run") == "true", Overwrite: q.Get("overwrite") == "true",
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
