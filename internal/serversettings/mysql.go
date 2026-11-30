package serversettings

import (
	"context"
	"errors"
	"maps"
	"slices"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// MariaDB server settings (ADM-DB-01): a preset sized for the server's
// memory, and the admin's own values over it.

// MySQLPresets are presets of MariaDB settings; sizes in MB.
var MySQLPresets = map[string]map[string]int64{
	"small": { // 1 to 2 GB of memory
		"innodb_buffer_pool_size": 256, "innodb_log_file_size": 64, "max_connections": 100,
		"tmp_table_size": 32, "max_heap_table_size": 32, "table_open_cache": 1000, "thread_cache_size": 16,
	},
	"medium": { // 4 to 8 GB
		"innodb_buffer_pool_size": 1024, "innodb_log_file_size": 256, "max_connections": 200,
		"tmp_table_size": 64, "max_heap_table_size": 64, "table_open_cache": 2000, "thread_cache_size": 32,
	},
	"large": { // 16 GB and more
		"innodb_buffer_pool_size": 4096, "innodb_log_file_size": 1024, "max_connections": 400,
		"tmp_table_size": 128, "max_heap_table_size": 128, "table_open_cache": 4000, "thread_cache_size": 64,
	},
}

// recommendedPreset is the preset for a server's memory.
func recommendedPreset(memMB int64) string {
	switch {
	case memMB >= 14000:
		return "large"
	case memMB >= 3500:
		return "medium"
	case memMB > 0:
		return "small"
	}
	return ""
}

// MySQLSettings are what the admin chose.
type MySQLSettings struct {
	Preset string           `json:"preset"` // "": MariaDB's defaults
	Custom map[string]int64 `json:"custom"` // over the preset
}

// MySQLView is the settings page.
type MySQLView struct {
	MySQLSettings
	Effective   map[string]int64            `json:"effective"`   // what is written
	Running     map[string]int64            `json:"running"`     // what MariaDB uses now; empty when it is not reachable
	MemoryMB    int64                       `json:"memory_mb"`   // the server's memory
	Recommended string                      `json:"recommended"` // the preset for that memory
	Presets     map[string]map[string]int64 `json:"presets"`
	Keys        []string                    `json:"keys"` // the settings that may be given
}

const mysqlKey = "mysql.tuning"

func (m MySQLSettings) effective() map[string]int64 {
	out := map[string]int64{}
	maps.Copy(out, MySQLPresets[m.Preset])
	maps.Copy(out, m.Custom)
	return out
}

func (s *Service) mysqlSettings(ctx context.Context) (MySQLSettings, error) {
	m := MySQLSettings{Custom: map[string]int64{}}
	if err := s.db.GetSetting(ctx, mysqlKey, &m); err != nil && !errors.Is(err, store.ErrNotFound) {
		return m, err
	}
	if m.Custom == nil {
		m.Custom = map[string]int64{}
	}
	return m, nil
}

func (s *Service) mysqlView(ctx context.Context, m MySQLSettings) MySQLView {
	keys := slices.Sorted(maps.Keys(agent.MySQLTunables))
	v := MySQLView{MySQLSettings: m, Effective: m.effective(), Running: map[string]int64{}, Presets: MySQLPresets, Keys: keys}
	if r, err := s.agent.MySQLVariables(ctx, &agentv1.MySQLVariablesRequest{}); err == nil {
		v.Running, v.MemoryMB = r.GetValues(), r.GetMemoryMb()
		if v.Running == nil {
			v.Running = map[string]int64{}
		}
	}
	v.Recommended = recommendedPreset(v.MemoryMB)
	return v
}

// GetMySQL returns the MariaDB settings (admins).
func (s *Service) GetMySQL(ctx context.Context, p *auth.Principal) (MySQLView, error) {
	if err := admin(p); err != nil {
		return MySQLView{}, err
	}
	m, err := s.mysqlSettings(ctx)
	if err != nil {
		return MySQLView{}, err
	}
	return s.mysqlView(ctx, m), nil
}

// SetMySQL saves the MariaDB settings; MariaDB restarts with them, or keeps
// its old ones if it does not start.
func (s *Service) SetMySQL(ctx context.Context, c auth.Client, p *auth.Principal, in MySQLSettings) (MySQLView, error) {
	if err := admin(p); err != nil {
		return MySQLView{}, err
	}
	if _, ok := MySQLPresets[in.Preset]; !ok && in.Preset != "" {
		return MySQLView{}, badField("preset", "small, medium, large or none")
	}
	if in.Custom == nil {
		in.Custom = map[string]int64{}
	}
	eff := in.effective()
	if err := agent.CheckMySQLTuning(eff, 0); err != nil {
		return MySQLView{}, badField("custom", err.Error())
	}
	if _, err := s.agent.MySQLTuningSet(ctx, &agentv1.MySQLTuningSetRequest{Values: eff}); err != nil {
		switch status.Code(err) {
		case codes.InvalidArgument:
			return MySQLView{}, badField("custom", status.Convert(err).Message())
		case codes.NotFound:
			return MySQLView{}, apperr.NewConflict("not_installed", "MariaDB is not installed")
		}
		return MySQLView{}, agentErr(err)
	}
	if err := s.db.SetSetting(ctx, mysqlKey, in); err != nil {
		return MySQLView{}, err
	}
	if err := s.audit.Record(ctx, event(c, p, "server.mysql", "", map[string]any{"preset": in.Preset, "custom": in.Custom})); err != nil {
		return MySQLView{}, err
	}
	return s.mysqlView(ctx, in), nil
}
