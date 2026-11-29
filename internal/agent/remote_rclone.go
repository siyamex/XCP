package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/execx"
	"github.com/siyamex/XCP/internal/validate"
)

// Destinations reached through rclone (ADM-BAK-02, ADR-0052): FTP/FTPS,
// Google Drive and Dropbox. The agent writes no rclone config: every call
// gets the destination in its environment (RCLONE_CONFIG_XCP_*), which only
// root can read, and passwords never appear on a command line.
const (
	RemoteFTP     = "ftp"
	RemoteDrive   = "gdrive"
	RemoteDropbox = "dropbox"
	RclonePath    = "/usr/bin/rclone"
	rcloneRemote  = "xcp"
	rcloneMaxRun  = 12 * time.Hour
	defaultFolder = "xcp-backups"
)

// RcloneKinds are the destination kinds rclone serves.
var RcloneKinds = []string{RemoteFTP, RemoteDrive, RemoteDropbox}

var (
	ftpUserRe  = regexp.MustCompile(`^[A-Za-z0-9_.@+-]{1,128}$`)
	clientIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)
	folderIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	// rclone's log lines start with a date and time.
	rcloneStampRe = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)
)

// checkToken checks an OAuth token as `rclone authorize` prints it.
func checkToken(tok string) error {
	if len(tok) > 8192 {
		return invalid("the token is too long")
	}
	var t struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal([]byte(tok), &t); err != nil || t.RefreshToken == "" && t.AccessToken == "" {
		return invalid("the token is the JSON that `rclone authorize` prints, like {\"access_token\":...,\"refresh_token\":...}")
	}
	return nil
}

// checkRclone validates an FTP, Google Drive or Dropbox destination.
func checkRclone(s RemoteSpec) error {
	if c, ok := cleanRemotePath(s.Path); !ok || c != strings.Trim(s.Path, "/") && s.Path != "" {
		return invalid("the folder %q is not a clean path", s.Path)
	}
	switch s.Kind {
	case RemoteFTP:
		if _, err := validate.IP(s.Host); err != nil {
			if d, derr := validate.Domain(s.Host); derr != nil || d != s.Host {
				return invalid("the FTP server %q is not a host name or an IP address", s.Host)
			}
		}
		if s.Port < 1 || s.Port > 65535 {
			return invalid("the FTP port is 1 to 65535")
		}
		if !ftpUserRe.MatchString(s.User) {
			return invalid("the FTP user name %q is not valid", s.User)
		}
		if s.Password == "" || len(s.Password) > 1024 || strings.ContainsAny(s.Password, "\r\n\x00") {
			return invalid("an FTP password of at most 1024 characters is needed")
		}
	case RemoteDrive, RemoteDropbox:
		if err := checkToken(s.Token); err != nil {
			return err
		}
		if s.ClientID != "" && !clientIDRe.MatchString(s.ClientID) || s.ClientSecret != "" && !clientIDRe.MatchString(s.ClientSecret) {
			return invalid("the client id or secret is not valid")
		}
		if (s.ClientID == "") != (s.ClientSecret == "") {
			return invalid("give both the client id and its secret, or neither")
		}
		if s.RootFolderID != "" && (s.Kind != RemoteDrive || !folderIDRe.MatchString(s.RootFolderID)) {
			return invalid("the root folder id is for Google Drive and looks like 1AbC...")
		}
	}
	return nil
}

// rcloneStore is a destination reached through the rclone program.
type rcloneStore struct {
	run  *execx.Runner
	env  []string
	base string // the folder at the destination
}

func openRclone(ctx context.Context, run *execx.Runner, s RemoteSpec) (remoteStore, error) {
	if run == nil {
		return nil, errors.New("rclone needs the command runner")
	}
	env, err := rcloneEnv(ctx, run, s)
	if err != nil {
		return nil, err
	}
	base := strings.Trim(s.Path, "/")
	if base == "" && s.Kind != RemoteFTP {
		base = defaultFolder
	}
	return &rcloneStore{run: run, env: env, base: base}, nil
}

// rcloneEnv describes the destination to rclone. The FTP password is
// obscured by rclone itself, reading it from its standard input.
func rcloneEnv(ctx context.Context, run *execx.Runner, s RemoteSpec) ([]string, error) {
	p := "RCLONE_CONFIG_" + strings.ToUpper(rcloneRemote) + "_"
	env := append(slices.Clone(execx.SafeEnv), "RCLONE_CONFIG=/nonexistent")
	switch s.Kind {
	case RemoteFTP:
		res, err := run.Run(ctx, execx.Cmd{Path: RclonePath, Args: []string{"obscure", "-"}, Stdin: strings.NewReader(s.Password), MaxOutput: 4096})
		if err != nil {
			return nil, fmt.Errorf("rclone: %w", err)
		}
		env = append(env, p+"TYPE=ftp", p+"HOST="+s.Host, p+"PORT="+strconv.Itoa(s.Port), p+"USER="+s.User,
			p+"PASS="+strings.TrimSpace(string(res.Stdout)))
		if s.UseTLS {
			env = append(env, p+"EXPLICIT_TLS=true")
		}
		if s.SkipVerify {
			env = append(env, p+"NO_CHECK_CERTIFICATE=true")
		}
	case RemoteDrive:
		env = append(env, p+"TYPE=drive", p+"SCOPE=drive.file", p+"TOKEN="+s.Token)
		if s.RootFolderID != "" {
			env = append(env, p+"ROOT_FOLDER_ID="+s.RootFolderID)
		}
	case RemoteDropbox:
		env = append(env, p+"TYPE=dropbox", p+"TOKEN="+s.Token)
	default:
		return nil, invalid("rclone does not serve %q here", s.Kind)
	}
	if s.ClientID != "" {
		env = append(env, p+"CLIENT_ID="+s.ClientID, p+"CLIENT_SECRET="+s.ClientSecret)
	}
	return env, nil
}

func (r *rcloneStore) target(parts ...string) string {
	return rcloneRemote + ":" + path.Join(append([]string{r.base}, parts...)...)
}

func (r *rcloneStore) rclone(ctx context.Context, c execx.Cmd, args ...string) (execx.Result, error) {
	c.Path, c.Env, c.Args = RclonePath, r.env, append([]string{"-q", "--ask-password=false"}, args...)
	if c.Timeout == 0 {
		c.Timeout = 10 * time.Minute
	}
	res, err := r.run.Run(ctx, c)
	if err != nil {
		return res, fmt.Errorf("%s", rcloneError(res, err))
	}
	return res, nil
}

// rcloneError keeps rclone's own message, without timestamps.
func rcloneError(res execx.Result, err error) string {
	var ee *execx.ExitError
	msg := ""
	if errors.As(err, &ee) {
		msg = ee.Stderr
	} else {
		msg = string(res.Stderr)
	}
	var lines []string
	for _, l := range strings.Split(msg, "\n") {
		l = rcloneStampRe.ReplaceAllString(l, "")
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return err.Error()
	}
	return strings.Join(lines[max(0, len(lines)-3):], "; ")
}

func (r *rcloneStore) Put(ctx context.Context, account, file string, rd io.Reader, size int64) error {
	_, err := r.rclone(ctx, execx.Cmd{Stdin: rd, Timeout: rcloneMaxRun}, "rcat", "--size", strconv.FormatInt(size, 10), r.target(account, file))
	return err
}

func (r *rcloneStore) Get(ctx context.Context, account, file string) (io.ReadCloser, error) {
	pr, pw := io.Pipe()
	go func() {
		_, err := r.rclone(ctx, execx.Cmd{Stdout: pw, Timeout: rcloneMaxRun}, "cat", r.target(account, file))
		pw.CloseWithError(err)
	}()
	return pr, nil
}

type rcloneEntry struct {
	Path    string    `json:"Path"`
	Size    int64     `json:"Size"`
	ModTime time.Time `json:"ModTime"`
	IsDir   bool      `json:"IsDir"`
}

func (r *rcloneStore) List(ctx context.Context, account string) ([]RemoteObject, error) {
	args := []string{"lsjson", "--files-only", "--no-mimetype", "-R", "--max-depth", "2", r.target()}
	if account != "" {
		args = []string{"lsjson", "--files-only", "--no-mimetype", r.target(account)}
	}
	res, err := r.rclone(ctx, execx.Cmd{MaxOutput: 32 << 20}, args...)
	if err != nil {
		if strings.Contains(err.Error(), "directory not found") || strings.Contains(err.Error(), "not found") {
			return nil, nil // nothing uploaded yet
		}
		return nil, err
	}
	var ents []rcloneEntry
	if err := json.Unmarshal(res.Stdout, &ents); err != nil {
		return nil, fmt.Errorf("rclone's listing: %w", err)
	}
	var out []RemoteObject
	for _, e := range ents {
		acct, file := account, e.Path
		if account == "" {
			var ok bool
			if acct, file, ok = strings.Cut(e.Path, "/"); !ok {
				continue
			}
		}
		if e.IsDir || strings.Contains(file, "/") || backupOwner(acct) != nil || CheckBackupFile(acct, file) != nil {
			continue
		}
		out = append(out, RemoteObject{Account: acct, File: file, Size: e.Size, Time: e.ModTime})
	}
	sortObjects(out)
	return out, nil
}

func (r *rcloneStore) Delete(ctx context.Context, account, file string) error {
	_, err := r.rclone(ctx, execx.Cmd{}, "deletefile", r.target(account, file))
	if err != nil && strings.Contains(err.Error(), "not found") {
		return nil
	}
	return err
}

func (r *rcloneStore) Check(ctx context.Context) error {
	if _, err := r.rclone(ctx, execx.Cmd{Timeout: time.Minute}, "mkdir", r.target()); err != nil {
		return fmt.Errorf("the destination cannot be reached: %w", err)
	}
	name := ".xcp-check-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := r.rclone(ctx, execx.Cmd{Stdin: strings.NewReader("ok"), Timeout: time.Minute}, "rcat", "--size", "2", r.target(name)); err != nil {
		return fmt.Errorf("the destination cannot be written to: %w", err)
	}
	_, err := r.rclone(ctx, execx.Cmd{Timeout: time.Minute}, "deletefile", r.target(name))
	return err
}

func (r *rcloneStore) Close() error { return nil }
