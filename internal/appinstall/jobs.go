package appinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
	out = hideSecrets(res.GetOutput(), steps)
	if res.GetFailedStep() >= 0 {
		what := fmt.Sprintf("step %d", res.GetFailedStep())
		if res.GetFailedStep() == 0 {
			what = "unpacking"
		}
		return out, true, fmt.Errorf("%s failed (exit %d): %s", what, res.GetExitCode(), strings.TrimSpace(tail(out, 1500)))
	}
	return out, true, nil
}

// hideSecrets blanks what the steps were given on standard input (passwords) out of their output: WP-CLI's --prompt prints the
// command back with the value it read, and the output is kept in the job's result.
func hideSecrets(out string, steps []agent.RecipeStep) string {
	for _, st := range steps {
		for _, line := range strings.Split(st.Stdin, "\n") {
			if v := strings.TrimSpace(line); len(v) >= 4 {
				out = strings.ReplaceAll(out, v, "[hidden]")
			}
		}
	}
	return out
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
	return versionFrom(out)
}

// appVersionRe is what a version looks like: 24.0.4, 6.2.2-rc1, 2026-07-14d.
var appVersionRe = regexp.MustCompile(`^v?[0-9]+[.-][0-9A-Za-z.+_-]{1,37}$`)

// versionFrom is the last word of the command's output that looks like a version. The agent's log puts the command line ("$ php -r ...")
// before the output, so a command that prints nothing must not yield the end of its own source as the version.
func versionFrom(out string) string {
	for _, line := range slices.Backward(strings.Split(out, "\n")) {
		if strings.HasPrefix(line, "$ ") {
			return "" // the log line of the command: it printed nothing after it
		}
		if f := strings.Fields(line); len(f) > 0 {
			if v := f[len(f)-1]; appVersionRe.MatchString(v) {
				return v
			}
			return ""
		}
	}
	return ""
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
	steps, err := s.openSteps(p, i)
	if err != nil {
		return nil, err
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
	res := map[string]any{"recipe": rc.ID, "version": version, "url": i.URL, "output": tail(out, 4000)}
	if rc.Cron != nil && s.cron != nil {
		// The app works without it; the result says why there is none, and the customer can add it on the cron page.
		id, err := s.cron.ForApp(ctx, j.CreatedBy, a.ID, rc.Cron.Schedule, rc.Cron.command(i.Folder))
		if err == nil {
			err = store.SetAppInstallCron(ctx, s.db.W, i.ID, id)
		}
		if err != nil {
			r.Logf("no cron job: %v", err)
			res["cron"] = "not added: " + err.Error()
		} else {
			res["cron"] = rc.Cron.Schedule + " " + rc.Cron.command(i.Folder)
		}
	}
	return res, nil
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

// openSteps decrypts a job's filled-in steps.
func (s *Service) openSteps(p stepsPayload, i *store.AppInstall) ([]agent.RecipeStep, error) {
	if p.StepsEnc == nil {
		return nil, nil
	}
	raw, err := s.box.Open(p.StepsEnc, stepsAD(i.ID))
	if err != nil {
		return nil, jobs.Permanent(err)
	}
	var steps []agent.RecipeStep
	if err := json.Unmarshal(raw, &steps); err != nil {
		return nil, jobs.Permanent(err)
	}
	return steps, nil
}

// cloneJob copies an install's files and database, then runs the recipe's clone steps in the copy (ADR-0180).
func (s *Service) cloneJob(ctx context.Context, j *jobs.Job, r jobs.Reporter) (any, error) {
	p, i, a, err := s.load(ctx, j)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (any, error) {
		if ferr := s.finish(ctx, i, err, ""); ferr != nil {
			return nil, ferr
		}
		return nil, jobs.Permanent(err)
	}
	src, err := store.AppInstallByID(ctx, s.db.R, p.CloneOf)
	if err != nil {
		return fail(errors.New("the install to copy is gone"))
	}
	steps, err := s.openSteps(p, i)
	if err != nil {
		return nil, err
	}
	r.Logf("copying ~/%s to ~/%s", src.Folder, i.Folder)
	res, err := s.agent.AccountTreeCopy(ctx, &agentv1.AccountTreeCopyRequest{
		FromUsername: a.Username, ToUsername: a.Username, ToUid: uint32(a.UID), //nolint:gosec // G115: UID is 10000..59999 by schema
		FromPath: src.Folder, ToPath: i.Folder,
	})
	if status.Code(err) != codes.InvalidArgument { // a refusal (a folder with files) wrote nothing; anything else may have
		if terr := store.SetAppInstallTouched(ctx, s.db.W, i.ID); terr != nil {
			return nil, terr
		}
	}
	if err != nil {
		return fail(fmt.Errorf("copy the files: %w", err))
	}
	r.Logf("copied %d files, %d bytes, %d links skipped", res.GetFiles(), res.GetBytes(), res.GetSkipped())
	if p.FromDB != "" {
		r.Logf("copying the database %s to %s", p.FromDB, p.ToDB)
		if _, err := s.agent.DatabaseCopy(ctx, &agentv1.DatabaseCopyRequest{Username: a.Username, From: p.FromDB, To: p.ToDB}); err != nil {
			return fail(fmt.Errorf("copy the database: %w", err))
		}
	}
	out := ""
	if len(steps) > 0 {
		var runErr error
		if out, _, runErr = s.run(ctx, a, i.Folder, nil, steps); runErr != nil {
			return fail(runErr)
		}
	}
	version := i.Version
	if rc := s.recipe(i.Recipe); rc != nil {
		if v := s.version(ctx, a, i, rc); v != "" {
			version = v
		}
	}
	if err := s.finish(ctx, i, nil, version); err != nil {
		return nil, err
	}
	return map[string]any{"from": src.Folder, "url": i.URL, "version": version, "output": tail(out, 4000)}, nil
}
