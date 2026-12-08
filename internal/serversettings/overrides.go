package serversettings

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
)

// The system file editor for allow-listed configuration overrides (ADM-SRV-11, ADR-0090).

// Override is a file the admin may write.
type Override struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	Size      int64  `json:"size"`
}

// OverrideText is what the admin wrote for a service.
type OverrideText struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

func overrideErr(field string, err error) error {
	switch status.Code(err) {
	case codes.InvalidArgument:
		return badField(field, status.Convert(err).Message())
	case codes.FailedPrecondition:
		return apperr.NewConflict("check_failed", status.Convert(err).Message())
	case codes.NotFound:
		return apperr.NewConflict("not_installed", status.Convert(err).Message())
	}
	return err
}

// Overrides lists the files of the editor (admins).
func (s *Service) Overrides(ctx context.Context, p *auth.Principal) ([]Override, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	res, err := s.agent.ConfigOverrideList(ctx, &agentv1.ConfigOverrideListRequest{})
	if err != nil {
		return nil, err
	}
	out := make([]Override, 0, len(res.GetItems()))
	for _, i := range res.GetItems() {
		out = append(out, Override{ID: i.GetId(), Path: i.GetPath(), Installed: i.GetInstalled(), Size: i.GetSize()})
	}
	return out, nil
}

// Override returns what the admin wrote for a service.
func (s *Service) Override(ctx context.Context, p *auth.Principal, id string) (OverrideText, error) {
	if err := admin(p); err != nil {
		return OverrideText{}, err
	}
	res, err := s.agent.ConfigOverrideGet(ctx, &agentv1.ConfigOverrideGetRequest{Id: id})
	if err != nil {
		return OverrideText{}, overrideErr("id", err)
	}
	return OverrideText{ID: id, Content: res.GetContent()}, nil
}

// SetOverride writes it: the service's own checker must accept the whole
// configuration, or nothing changes. The text is not put into the audit log, only its size.
func (s *Service) SetOverride(ctx context.Context, c auth.Client, p *auth.Principal, id, content string) (OverrideText, error) {
	if err := admin(p); err != nil {
		return OverrideText{}, err
	}
	res, err := s.agent.ConfigOverrideSet(ctx, &agentv1.ConfigOverrideSetRequest{Id: id, Content: content})
	if err != nil {
		return OverrideText{}, overrideErr("content", err)
	}
	if res.GetChanged() {
		if err := s.audit.Record(ctx, event(c, p, "server.override", id, map[string]any{"id": id, "bytes": len(content)})); err != nil {
			return OverrideText{}, err
		}
	}
	return s.Override(ctx, p, id)
}
