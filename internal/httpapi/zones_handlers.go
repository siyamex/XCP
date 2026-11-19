package httpapi

import (
	"net/http"

	"github.com/siyamex/XCP/internal/zones"
)

func (s *Server) listZones(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	items, err := s.Zones.List(r.Context(), principal(r), q.Get("account_id"), q.Get("search"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) getZone(w http.ResponseWriter, r *http.Request) error {
	z, err := s.Zones.Get(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, z)
	return nil
}

func (s *Server) updateZone(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		MailRouting string `json:"mail_routing"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	z, err := s.Zones.SetMailRouting(r.Context(), client(r), principal(r), r.PathValue("id"), in.MailRouting)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, z)
	return nil
}

func (s *Server) exportZone(w http.ResponseWriter, r *http.Request) error {
	name, text, err := s.Zones.Export(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(text)) //nolint:gosec // plain text attachment with nosniff, never HTML
	return nil
}

func (s *Server) importZone(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Text string `json:"text"`
	}
	if err := decodeJSONLimit(w, r, &in, zones.MaxZoneFile+4096); err != nil {
		return err
	}
	res, err := s.Zones.Import(r.Context(), client(r), principal(r), r.PathValue("id"), in.Text)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) addRecord(w http.ResponseWriter, r *http.Request) error {
	var in zones.RecordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	rec, err := s.Zones.AddRecord(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, rec) // served once the job in rec.job_id has run
	return nil
}

func (s *Server) updateRecord(w http.ResponseWriter, r *http.Request) error {
	var in zones.RecordInput
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	rec, err := s.Zones.UpdateRecord(r.Context(), client(r), principal(r), r.PathValue("id"), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, rec)
	return nil
}

func (s *Server) deleteRecord(w http.ResponseWriter, r *http.Request) error {
	jobID, err := s.Zones.DeleteRecord(r.Context(), client(r), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
	return nil
}

func (s *Server) getDNSSettings(w http.ResponseWriter, r *http.Request) error {
	v, err := s.Zones.GetSettings(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) bulkDNSTTL(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		TTL uint32 `json:"ttl"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Zones.SetAllTTL(r.Context(), client(r), principal(r), in.TTL)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) bulkMailRouting(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		MailRouting string `json:"mail_routing"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Zones.SetAllMailRouting(r.Context(), client(r), principal(r), in.MailRouting)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) resetZone(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	res, err := s.Zones.Reset(r.Context(), client(r), principal(r), r.PathValue("id"), in.Confirm)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) checkDNSSync(w http.ResponseWriter, r *http.Request) error {
	rep, err := s.Zones.SyncCheck(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rep)
	return nil
}

func (s *Server) repairDNSSync(w http.ResponseWriter, r *http.Request) error {
	n, err := s.Zones.SyncRepair(r.Context(), client(r), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int{"queued": n})
	return nil
}

func (s *Server) listOrphanZones(w http.ResponseWriter, r *http.Request) error {
	items, err := s.Zones.OrphanZones(r.Context(), principal(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) deleteOrphanZone(w http.ResponseWriter, r *http.Request) error {
	if err := s.Zones.DeleteOrphanZone(r.Context(), client(r), principal(r), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) saveDNSSettings(w http.ResponseWriter, r *http.Request) error {
	var in zones.Settings
	if err := decodeJSON(w, r, &in); err != nil {
		return err
	}
	set, queued, err := s.Zones.SaveSettings(r.Context(), client(r), principal(r), in)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": set, "zones_queued": queued})
	return nil
}

// checkZone compares the zone with what the internet sees (USR-DNS-07).
func (s *Server) checkZone(w http.ResponseWriter, r *http.Request) error {
	c, err := s.Zones.Check(r.Context(), principal(r), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, c)
	return nil
}
