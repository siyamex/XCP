package alerts

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// RestartedSuffix marks the finding of a service restarted automatically:
// it opens an alert at once (and resolves at the next look).
const RestartedSuffix = ":restarted"

// notRestarted are the services the check cannot restart: the panel runs
// the check, and the agent does the restart.
var notRestarted = []string{"panel-api", "agent"}

// restartWait is how long a restarted service gets to come up.
var restartWait = 3 * time.Second

// autoRestart restarts a stopped service when the settings allow it and it
// was not restarted too often. done reports that it tried; the finding then
// says how it went.
func (s *Service) autoRestart(ctx context.Context, set Settings, id, detail string) (f Finding, done bool, err error) {
	if !set.AutoRestart || slices.Contains(set.NoRestart, id) || slices.Contains(notRestarted, id) {
		return Finding{}, false, nil
	}
	if held, err := store.HeldServices(ctx, s.db); err != nil {
		return Finding{}, false, err
	} else if slices.Contains(held, id) {
		return Finding{}, false, nil // the admin stopped it
	}
	now := s.Now().UTC()
	n, err := store.CountServiceRestarts(ctx, s.db.R, id, now.Add(-time.Hour))
	if err != nil {
		return Finding{}, false, err
	}
	if n >= MaxRestartsPerHour {
		return Finding{
			KindService, id, Critical, fmt.Sprintf("Service %s is not running", id),
			fmt.Sprintf("%s It was restarted %d times in the last hour; it is left alone now.", detail, n),
		}, true, nil
	}
	ok, why := true, ""
	if _, err := s.agent.ServiceAction(ctx, &agentv1.ServiceActionRequest{Service: id, Action: agentv1.ServiceActionKind_SERVICE_ACTION_KIND_RESTART}); err != nil {
		ok, why = false, err.Error()
	} else {
		time.Sleep(restartWait)
		r, err := s.agent.ServiceStatus(ctx, &agentv1.ServiceStatusRequest{Service: id})
		switch {
		case err != nil:
			ok, why = false, err.Error()
		case r.GetActiveState() != "active" && r.GetActiveState() != "activating":
			ok, why = false, fmt.Sprintf("still %s (%s)", r.GetActiveState(), r.GetSubState())
		}
	}
	if err := store.InsertServiceRestart(ctx, s.db.W, store.ServiceRestart{ID: ids.New(), Service: id, OK: ok, Detail: why, CreatedAt: now}); err != nil {
		return Finding{}, false, err
	}
	if !ok {
		return Finding{
			KindService, id, Critical, fmt.Sprintf("Service %s is not running", id),
			fmt.Sprintf("%s Restarting it failed: %s", detail, why),
		}, true, nil
	}
	return Finding{
		KindService, id + RestartedSuffix, Warning, fmt.Sprintf("Service %s was restarted", id),
		fmt.Sprintf("%s XCP restarted it and it runs again.", detail),
	}, true, nil
}

// RestartView is an automatic restart as the panel shows it.
type RestartView struct {
	ID        string    `json:"id"`
	Service   string    `json:"service"`
	OK        bool      `json:"ok"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// Restarts lists the latest automatic restarts (admins).
func (s *Service) Restarts(ctx context.Context, p *auth.Principal) ([]RestartView, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	list, err := store.RecentServiceRestarts(ctx, s.db.R, 50)
	if err != nil {
		return nil, err
	}
	out := make([]RestartView, 0, len(list))
	for _, r := range list {
		out = append(out, RestartView{ID: r.ID, Service: r.Service, OK: r.OK, Detail: r.Detail, CreatedAt: r.CreatedAt})
	}
	return out, nil
}
