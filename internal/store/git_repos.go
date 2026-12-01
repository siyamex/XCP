package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// GitRepo is an account's repository with deploys (USR-APP-06).
type GitRepo struct {
	ID         string
	AccountID  string
	Name       string
	Remote     string
	Branch     string
	DeployKey  string
	KeyEnc     []byte
	SecretEnc  []byte
	Status     string
	Detail     string
	CommitID   string
	DeployedAt *time.Time
	CreatedAt  time.Time
}

const gitColumns = `id, account_id, name, remote, branch, deploy_key, key_enc, secret_enc, status, detail, commit_id, deployed_at, created_at`

func scanGitRepo(sc scanner) (*GitRepo, error) {
	var r GitRepo
	var deployed sql.NullString
	var created string
	err := sc.Scan(&r.ID, &r.AccountID, &r.Name, &r.Remote, &r.Branch, &r.DeployKey, &r.KeyEnc, &r.SecretEnc, &r.Status, &r.Detail, &r.CommitID, &deployed, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var errs [2]error
	r.DeployedAt, errs[0] = NullTime(deployed)
	r.CreatedAt, errs[1] = ParseTime(created)
	return &r, errors.Join(errs[:]...)
}

// InsertGitRepo adds a repository; ErrConflict: the name is taken.
func InsertGitRepo(ctx context.Context, q querier, r *GitRepo) error {
	_, err := q.ExecContext(ctx, `INSERT INTO git_repos (id, account_id, name, remote, branch, deploy_key, key_enc, secret_enc, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.ID, r.AccountID, r.Name, r.Remote, r.Branch, r.DeployKey, r.KeyEnc, r.SecretEnc, FormatTime(r.CreatedAt))
	if uniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// GitRepoByID returns one repository.
func GitRepoByID(ctx context.Context, q querier, id string) (*GitRepo, error) {
	return scanGitRepo(q.QueryRowContext(ctx, `SELECT `+gitColumns+` FROM git_repos WHERE id = ?`, id))
}

// AccountGitRepos lists an account's repositories by name.
func AccountGitRepos(ctx context.Context, q querier, accountID string) ([]GitRepo, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+gitColumns+` FROM git_repos WHERE account_id = ? ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitRepo{}
	for rows.Next() {
		r, err := scanGitRepo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// SetGitRepoStatus records a deploy's state.
func SetGitRepoStatus(ctx context.Context, q querier, id, status, detail, commit string, at *time.Time) error {
	var ts any
	if at != nil {
		ts = FormatTime(*at)
	}
	_, err := q.ExecContext(ctx, `UPDATE git_repos SET status = ?, detail = ?, commit_id = CASE WHEN ? = '' THEN commit_id ELSE ? END,
		deployed_at = COALESCE(?, deployed_at) WHERE id = ?`, status, detail, commit, commit, ts, id)
	return err
}

// SetGitRepoSecret replaces the webhook's secret.
func SetGitRepoSecret(ctx context.Context, q querier, id string, secretEnc []byte) error {
	_, err := q.ExecContext(ctx, `UPDATE git_repos SET secret_enc = ? WHERE id = ?`, secretEnc, id)
	return err
}

// SetGitRepoBranch changes the branch deployed.
func SetGitRepoBranch(ctx context.Context, q querier, id, branch string) error {
	_, err := q.ExecContext(ctx, `UPDATE git_repos SET branch = ? WHERE id = ?`, branch, id)
	return err
}

// DeleteGitRepo removes a repository's record (its folder stays).
func DeleteGitRepo(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM git_repos WHERE id = ?`, id)
	return err
}
