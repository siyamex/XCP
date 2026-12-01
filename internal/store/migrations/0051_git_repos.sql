-- Git repositories with deploys (USR-APP-06): cloned from a remote or made
-- empty under ~/repositories, deployed by the panel, a webhook or a button.

CREATE TABLE git_repos (
    id             TEXT PRIMARY KEY,
    account_id     TEXT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    name           TEXT NOT NULL,           -- the folder ~/repositories/<name>
    remote         TEXT NOT NULL DEFAULT '',-- clone URL; '' = made empty here
    branch         TEXT NOT NULL,
    deploy_key     TEXT NOT NULL,           -- public, OpenSSH format
    key_enc        BLOB NOT NULL,           -- private, encrypted with the master key
    secret_enc     BLOB NOT NULL,           -- the webhook's secret, encrypted
    status         TEXT NOT NULL DEFAULT '',-- the last deploy: '', running, ok, failed
    detail         TEXT NOT NULL DEFAULT '',
    commit_id      TEXT NOT NULL DEFAULT '',
    deployed_at    TEXT,
    created_at     TEXT NOT NULL,
    UNIQUE (account_id, name)
) STRICT;
