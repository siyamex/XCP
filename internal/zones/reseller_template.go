package zones

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// A reseller's own zone template (RSL-DNS-03, ADR-0081): the records the
// zones of their customers' new domains start with, instead of the server's.

func resellerTemplateKey(resellerID string) string { return "dns.template." + resellerID }

type resellerTemplate struct {
	Records []TemplateRecord `json:"records"`
}

// templateFor is the template for the zones of an owner's accounts: the
// reseller's own if they have one, else the server's.
func (s *Service) templateFor(ctx context.Context, set Settings, ownerID string) ([]TemplateRecord, error) {
	if ownerID == "" {
		return set.Template, nil
	}
	var t resellerTemplate
	err := s.db.GetSetting(ctx, resellerTemplateKey(ownerID), &t)
	if errors.Is(err, store.ErrNotFound) || (err == nil && len(t.Records) == 0) {
		return set.Template, nil
	}
	return t.Records, err
}

// TemplateView is a reseller's zone template.
type TemplateView struct {
	Custom   bool             `json:"custom"`  // their own; else the server's applies
	Records  []TemplateRecord `json:"records"` // the one in use
	Server   []TemplateRecord `json:"server"`  // the server's, to start from
	MaxCount int              `json:"max_records"`
}

func reseller(p *auth.Principal) error {
	if p == nil || p.Login.Role != store.RoleReseller {
		return apperr.ErrForbidden
	}
	return nil
}

// ResellerTemplate returns the template a reseller's customers' new zones use.
func (s *Service) ResellerTemplate(ctx context.Context, p *auth.Principal) (TemplateView, error) {
	if err := reseller(p); err != nil {
		return TemplateView{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return TemplateView{}, err
	}
	var t resellerTemplate
	if err := s.db.GetSetting(ctx, resellerTemplateKey(p.Login.ID), &t); err != nil && !errors.Is(err, store.ErrNotFound) {
		return TemplateView{}, err
	}
	v := TemplateView{Custom: len(t.Records) > 0, Records: t.Records, Server: set.Template, MaxCount: MaxTemplateRecords}
	if !v.Custom {
		v.Records = set.Template
	}
	return v, nil
}

// SetResellerTemplate saves a reseller's template; no records: the server's
// applies again. It applies to zones made from now on, and to a reset of a
// zone; zones that exist are not changed. NS and SOA records are the server's
// to give and are refused.
func (s *Service) SetResellerTemplate(ctx context.Context, c auth.Client, p *auth.Principal, in []TemplateRecord) (TemplateView, error) {
	if err := reseller(p); err != nil {
		return TemplateView{}, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return TemplateView{}, err
	}
	recs, err := checkTemplate(in, set.TTL)
	if err != nil {
		return TemplateView{}, err
	}
	if i := slices.IndexFunc(recs, func(r TemplateRecord) bool { return r.Type == "NS" || r.Type == "SOA" }); i >= 0 {
		return TemplateView{}, &validate.Error{Field: "template", Code: validate.CodeFormat, Message: "NS and SOA records are given by the server"}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutSetting(ctx, tx, resellerTemplateKey(p.Login.ID), resellerTemplate{Records: recs}); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "dns.reseller_template", "", "dns", p.Login.ID, map[string]any{"records": len(recs)}))
	})
	if err != nil {
		return TemplateView{}, err
	}
	return s.ResellerTemplate(ctx, p)
}
