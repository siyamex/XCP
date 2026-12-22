package appinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
)

func protoSteps(steps []agent.RecipeStep) []*agentv1.RecipeStep {
	out := make([]*agentv1.RecipeStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, &agentv1.RecipeStep{Argv: s.Argv, Stdin: s.Stdin, WritePath: s.WritePath, WriteContent: s.WriteContent, WriteMode: s.WriteMode})
	}
	return out
}

// load reads a job's install and account.
func (s *Service) load(ctx context.Context, j *jobs.Job) (stepsPayload, *store.AppInstall, *store.Account, error) {
	var p stepsPayload
	if err := json.Unmarshal(j.Payload, &p); err != nil || p.InstallID == "" {
		return p, nil, nil, jobs.Permanent(fmt.Errorf("bad job payload: %s", j.Payload))
	}
	i, err := store.AppInstallByID(ctx, s.db.R, p.InstallID)
	if err != nil {
		return p, nil, nil, jobs.Permanent(err)
	}
	a, err := s.db.AccountByID(ctx, i.AccountID)
	if err != nil {
		return p, nil, nil, jobs.Permanent(err)
	}
	return p, i, a, nil
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// run runs steps (and the archive, when given) and reports a failure as an
// error. touched tells whether the agent got as far as the folder: an error
// of the call itself (a folder in use, a bad download) leaves it as it was.
func (s *Service) run(ctx context.Context, a *store.Account, folder string, archive *Archive, steps []agent.RecipeStep) (out string, touched bool, err error) {
	req := &agentv1.RecipeRunRequest{Username: a.Username, Folder: folder, Steps: protoSteps(steps)}
	if archive != nil {
		req.Archive = &agentv1.RecipeArchive{Url: archive.URL, Sha256: archive.SHA256, Strip: uint32(archive.Strip)} //nolint:gosec // G115: 0..3
	}
	res, err := s.agent.RecipeRun(ctx, req)
	if err != nil {
		return "", false, err
	}
	if res.GetFailedStep() >= 0 {
		what := fmt.Sprintf("step %d", res.GetFailedStep())
		if res.GetFailedStep() == 0 {
			what = "unpacking"
		}
		return res.GetOutput(), true, fmt.Errorf("%s failed (exit %d): %s", what, res.GetExitCode(), strings.TrimSpace(tail(res.GetOutput(), 1500)))
	}
	return res.GetOutput(), true, nil
}

// version asks the app its version; "" when the recipe cannot say.
func (s *Service) version(ctx context.Context, a *store.Account, i *store.AppInstall, r *Recipe) string {
	if len(r.VersionCmd) == 0 {
		return ""
	}
	out, _, err := s.run(ctx, a, i.Folder, nil, fill(r.VersionCmd, nil))
	if err != nil {
		return ""
	}
	lines := strings.Fields(out)
	if len(lines) == 0 {
		return ""
	}
	v := lines[len(lines)-1]
	if len(v) > 40 {
		return ""
	}
	return v
}

func (s *Service) finish(ctx context.Context, i *store.AppInstall, err error, version string) error {
	if err != nil {
		return store.SetAppInstallStatus(ctx, s.db.W, i.ID, store.InstallFailed, tail(err.Error(), 2000), version)
	}
	return store.SetAppInstallStatus(ctx, s.db.W, i.ID, store.InstallOK, "", version)
}

func (s *Service) installJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	p, i, a, err := s.load(ctx, j)
	if err != nil {
		return nil, err
	}
	rc := s.recipe(i.Recipe)
	if rc == nil {
		return nil, jobs.Permanent(fmt.Errorf("recipe %s is gone", i.Recipe))
	}
	raw, err := s.box.Open(p.StepsEnc, stepsAD(i.ID))
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	var steps []agent.RecipeStep
	if err := json.Unmarshal(raw, &steps); err != nil {
		return nil, jobs.Permanent(err)
	}
	r.Logf("installing %s %s into ~/%s", rc.Name, rc.Version, i.Folder)
	out, touched, runErr := s.run(ctx, a, i.Folder, &rc.Archive, steps)
	if touched {
		if err := store.SetAppInstallTouched(ctx, s.db.W, i.ID); err != nil {
			return nil, err
		}
	}
	version := ""
	if runErr == nil {
		version = s.version(ctx, a, i, rc)
		if version == "" {
			version = rc.Version
		}
	}
	if err := s.finish(ctx, i, runErr, version); err != nil {
		return nil, err
	}
	if runErr != nil {
		return nil, jobs.Permanent(runErr)
	}
	return map[string]any{"recipe": rc.ID, "version": version, "url": i.URL, "output": tail(out, 4000)}, nil
}

func (s *Service) updateJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	pl, i, a, err := s.load(ctx, j)
	if err != nil {
		return nil, err
	}
	if pl.BackupID != "" {
		b, err := s.db.BackupByID(ctx, pl.BackupID)
		if err != nil || b.Status != store.BackupOK {
			return nil, jobs.Permanent(errors.New("the backup made before the update did not finish, so the app was not updated"))
		}
		r.Logf("backed up first: %s", b.ID)
	}
	rc := s.recipe(i.Recipe)
	if rc == nil {
		return nil, jobs.Permanent(fmt.Errorf("recipe %s is gone", i.Recipe))
	}
	r.Logf("updating %s in ~/%s", rc.Name, i.Folder)
	out, _, runErr := s.run(ctx, a, i.Folder, nil, fill(rc.Update, nil))
	version := s.version(ctx, a, i, rc)
	if err := s.finish(ctx, i, runErr, version); err != nil {
		return nil, err
	}
	if runErr != nil {
		return nil, jobs.Permanent(runErr)
	}
	return map[string]any{"version": version, "output": tail(out, 4000)}, nil
}

func (s *Service) removeJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	_, i, a, err := s.load(ctx, j)
	if err != nil {
		return nil, err
	}
	if i.Touched {
		r.Logf("emptying ~/%s", i.Folder)
		if _, err := s.agent.FolderClear(ctx, &agentv1.FolderClearRequest{Username: a.Username, Folder: i.Folder}); err != nil {
			return nil, err
		}
	} else {
		r.Logf("the install never wrote into ~/%s: its files stay", i.Folder)
	}
	if err := store.DeleteAppInstall(ctx, s.db.W, i.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return map[string]string{"removed": i.Folder}, nil
}
