package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/execx"
)

const testToken = `{"access_token":"ya29.x","token_type":"Bearer","refresh_token":"1//r","expiry":"2026-12-01T00:00:00Z"}`

func TestCheckRcloneRemotes(t *testing.T) {
	good := []RemoteSpec{
		{Kind: RemoteFTP, Host: "ftp.example.com", Port: 21, User: "backup@example.com", Password: "pw", Path: "backups", UseTLS: true},
		{Kind: RemoteDrive, Token: testToken, Path: "Server backups"[:6]},
		{Kind: RemoteDrive, Token: testToken, RootFolderID: "1AbCdEf_-x", ClientID: "123.apps.googleusercontent.com", ClientSecret: "GOCSPX-abc"},
		{Kind: RemoteDropbox, Token: testToken},
	}
	for _, s := range good {
		if err := CheckRemote(s); err != nil {
			t.Errorf("%s: %v", s.Kind, err)
		}
	}
	for name, s := range map[string]RemoteSpec{
		"ftp host":            {Kind: RemoteFTP, Host: "bad host", Port: 21, User: "u", Password: "p"},
		"ftp port":            {Kind: RemoteFTP, Host: "h.example", Port: 0, User: "u", Password: "p"},
		"ftp user":            {Kind: RemoteFTP, Host: "h.example", Port: 21, User: "a b", Password: "p"},
		"ftp no password":     {Kind: RemoteFTP, Host: "h.example", Port: 21, User: "u"},
		"ftp password nl":     {Kind: RemoteFTP, Host: "h.example", Port: 21, User: "u", Password: "p\nx"},
		"ftp path":            {Kind: RemoteFTP, Host: "h.example", Port: 21, User: "u", Password: "p", Path: "../up"},
		"drive no token":      {Kind: RemoteDrive},
		"drive token text":    {Kind: RemoteDrive, Token: "not json"},
		"drive empty token":   {Kind: RemoteDrive, Token: `{"token_type":"Bearer"}`},
		"client id only":      {Kind: RemoteDropbox, Token: testToken, ClientID: "abc"},
		"folder on dropbox":   {Kind: RemoteDropbox, Token: testToken, RootFolderID: "1Ab"},
		"bad client secret":   {Kind: RemoteDrive, Token: testToken, ClientID: "a", ClientSecret: "b c"},
		"unknown kind":        {Kind: "onedrive", Token: testToken},
		"newline in folderid": {Kind: RemoteDrive, Token: testToken, RootFolderID: "a\nb"},
	} {
		if err := CheckRemote(s); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRcloneEnv(t *testing.T) {
	env, err := rcloneEnv(context.Background(), nil, RemoteSpec{Kind: RemoteDrive, Token: testToken, RootFolderID: "1Ab", ClientID: "id", ClientSecret: "sec"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"RCLONE_CONFIG_XCP_TYPE=drive", "RCLONE_CONFIG_XCP_SCOPE=drive.file", "RCLONE_CONFIG_XCP_TOKEN=" + testToken,
		"RCLONE_CONFIG_XCP_ROOT_FOLDER_ID=1Ab", "RCLONE_CONFIG_XCP_CLIENT_SECRET=sec", "RCLONE_CONFIG=/nonexistent",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %s in\n%s", want, joined)
		}
	}
	// The token stays one variable: a value cannot add settings.
	if strings.Count(joined, "RCLONE_CONFIG_XCP_") != 6 {
		t.Errorf("variables:\n%s", joined)
	}
	if _, err := rcloneEnv(context.Background(), nil, RemoteSpec{Kind: "local"}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("an unknown kind: %v", err)
	}
	r := &rcloneStore{base: "xcp-backups"}
	if got := r.target("alice", "alice-20261102T101500Z.tar.zst"); got != "xcp:xcp-backups/alice/alice-20261102T101500Z.tar.zst" {
		t.Errorf("target %q", got)
	}
	msg := rcloneError(execx.Result{}, &execx.ExitError{Stderr: "2026/11/29 16:00:00 ERROR : Attempt 1/3 failed\n2026/11/29 16:00:01 Failed to create file system: 530 Login incorrect.\n"})
	if msg != "ERROR : Attempt 1/3 failed; Failed to create file system: 530 Login incorrect." {
		t.Errorf("message %q", msg)
	}
}
