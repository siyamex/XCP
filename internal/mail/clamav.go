package mail

import (
	"context"
	"fmt"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// ClamAVMinMemoryMB is the memory below which ClamAV is refused: clamd
// holds about 1 GB of signatures.
const ClamAVMinMemoryMB = 1900

// ClamAV is the virus scanner's state (ADM-MAIL-06).
type ClamAV struct {
	Enabled    bool       `json:"enabled"`   // the mail settings turn it on
	Installed  bool       `json:"installed"` // xcp-install installed it
	Running    bool       `json:"running"`   // clamd is up
	Updater    bool       `json:"updater"`   // freshclam is up
	Version    int        `json:"version"`   // of the daily signatures; 0: none yet
	Signatures int        `json:"signatures"`
	Updated    *time.Time `json:"updated_at,omitempty"`
	MemoryMB   int64      `json:"memory_mb"`
}

// ClamAV reports the virus scanner (admins).
func (s *Service) ClamAV(ctx context.Context, p *auth.Principal) (ClamAV, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return ClamAV{}, apperr.ErrForbidden
	}
	st, err := s.load(ctx)
	if err != nil {
		return ClamAV{}, err
	}
	r, err := s.agent.ClamAVStatus(ctx, &agentv1.ClamAVStatusRequest{})
	if err != nil {
		return ClamAV{}, err
	}
	out := ClamAV{
		Enabled: st.Antivirus, Installed: r.GetInstalled(), Running: r.GetRunning(), Updater: r.GetUpdater(),
		Version: int(r.GetVersion()), Signatures: int(r.GetSignatures()), MemoryMB: r.GetMemoryMb(),
	}
	if u := r.GetUpdatedUnix(); u > 0 {
		t := time.Unix(u, 0).UTC()
		out.Updated = &t
	}
	return out, nil
}

// clamAVReady refuses to turn ClamAV on where it is missing or would not fit.
func (s *Service) clamAVReady(ctx context.Context) error {
	r, err := s.agent.ClamAVStatus(ctx, &agentv1.ClamAVStatusRequest{})
	if err != nil {
		return err
	}
	switch {
	case !r.GetInstalled():
		return &validate.Error{Field: "antivirus", Code: validate.CodeFormat, Message: "ClamAV is not installed: run xcp-install again"}
	case r.GetMemoryMb() > 0 && r.GetMemoryMb() < ClamAVMinMemoryMB:
		return &validate.Error{
			Field: "antivirus", Code: validate.CodeFormat,
			Message: fmt.Sprintf("ClamAV needs about 1 GB of memory for itself: this server has %d MB", r.GetMemoryMb()),
		}
	}
	return nil
}
