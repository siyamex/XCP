package serversettings

import (
	"context"
	"errors"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// LogRotate is how one kind of log is rotated (ADM-WEB-08).
type LogRotate struct {
	Frequency string `json:"frequency"` // daily, weekly or monthly
	Keep      int    `json:"keep"`      // rotated copies kept
	Compress  bool   `json:"compress"`
	MaxSizeMB int    `json:"max_size_mb"` // 0: no size limit
}

// LogRotation are the log rotation settings: the sites' logs, the FTP
// transfer log, the mail logs and the journal (the panel and every service).
type LogRotation struct {
	Web          LogRotate `json:"web"`
	FTP          LogRotate `json:"ftp"`
	Mail         LogRotate `json:"mail"`
	JournalMaxMB int       `json:"journal_max_mb"` // 0: journald's default
	JournalDays  int       `json:"journal_days"`   // 0: no age limit
}

const logRotationKey = "logs.rotation"

func rotateFrom(l agent.LogRotate) LogRotate {
	return LogRotate{Frequency: l.Frequency, Keep: l.Keep, Compress: l.Compress, MaxSizeMB: l.MaxSizeMB}
}

func (l LogRotate) agent() agent.LogRotate {
	return agent.LogRotate{Frequency: l.Frequency, Keep: l.Keep, Compress: l.Compress, MaxSizeMB: l.MaxSizeMB}
}

func (l LogRotate) proto() *agentv1.LogRotate {
	return &agentv1.LogRotate{Frequency: l.Frequency, Keep: int32(l.Keep), Compress: l.Compress, MaxSizeMb: int32(l.MaxSizeMB)} //nolint:gosec // G115: validated small
}

// DefaultLogRotation is what xcp-install sets up.
var DefaultLogRotation = LogRotation{
	Web: rotateFrom(agent.DefaultLogRotation.Web), FTP: rotateFrom(agent.DefaultLogRotation.FTP), Mail: rotateFrom(agent.DefaultLogRotation.Mail),
}

func (r LogRotation) agent() agent.LogRotation {
	return agent.LogRotation{Web: r.Web.agent(), FTP: r.FTP.agent(), Mail: r.Mail.agent(), JournalMaxMB: r.JournalMaxMB, JournalDays: r.JournalDays}
}

// GetLogRotation returns the log rotation settings (admins).
func (s *Service) GetLogRotation(ctx context.Context, p *auth.Principal) (LogRotation, error) {
	if err := admin(p); err != nil {
		return LogRotation{}, err
	}
	r := DefaultLogRotation
	if err := s.db.GetSetting(ctx, logRotationKey, &r); err != nil && !errors.Is(err, store.ErrNotFound) {
		return LogRotation{}, err
	}
	return r, nil
}

// SetLogRotation saves the log rotation settings; the agent writes them.
func (s *Service) SetLogRotation(ctx context.Context, c auth.Client, p *auth.Principal, in LogRotation) (LogRotation, error) {
	if err := admin(p); err != nil {
		return LogRotation{}, err
	}
	if err := agent.CheckLogRotation(in.agent()); err != nil {
		return LogRotation{}, badField("logs", err.Error())
	}
	if _, err := s.agent.LogRotationSet(ctx, &agentv1.LogRotationSetRequest{
		Web: in.Web.proto(), Ftp: in.FTP.proto(), Mail: in.Mail.proto(),
		JournalMaxMb: int32(in.JournalMaxMB), JournalDays: int32(in.JournalDays), //nolint:gosec // G115: validated small
	}); err != nil {
		return LogRotation{}, agentErr(err)
	}
	if err := s.db.SetSetting(ctx, logRotationKey, in); err != nil {
		return LogRotation{}, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.logs", "", map[string]any{"settings": in})); err != nil {
		return LogRotation{}, err
	}
	return in, nil
}
