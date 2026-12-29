package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/fsx"
)

// The app installer (USR-APP-01, ADR-0060): an archive pinned by SHA-256
// is downloaded by the agent, checked, unpacked by tar running as the
// account into an empty folder of its home, then fixed commands of a few
// tools run there as the account.
const (
	RecipeCacheDir    = "/var/cache/xcp/recipes"
	PHPPath           = "/usr/bin/php"
	FindPath          = "/usr/bin/find"
	TarPath           = "/usr/bin/tar"
	InstallPath       = "/usr/bin/install"
	DDPath            = "/usr/bin/dd"
	ChmodPath         = "/usr/bin/chmod"
	RecipeMaxArchive  = 512 << 20
	RecipeMaxSteps    = 20
	RecipeMaxArgs     = 64
	RecipeMaxArg      = 4096
	RecipeMaxFile     = 64 << 10
	RecipeStepTime    = 15 * time.Minute
	recipeDownloadMax = 20 * time.Minute
)

// RecipeTools are the programs a recipe step may run, by name.
var RecipeTools = map[string]string{"wp": WPCLIPath, "php": PHPPath, "composer": ComposerPath}

// RecipeArchive is an app's pinned download.
type RecipeArchive struct {
	URL    string
	SHA256 string
	Strip  int // leading folders to drop, like tar --strip-components
}

// RecipeStep is one command: argv[0] names a RecipeTools entry.
type RecipeStep struct {
	Argv  []string
	Stdin string // secrets go here, never on the command line
	// A step that writes a file instead (ADR-0125): the path is relative to the folder; the content may hold secrets and is never logged.
	WritePath    string
	WriteContent string
	WriteMode    uint32
}

// RecipeRun is an install, update or version check in a folder.
type RecipeRun struct {
	Username string
	Folder   string         // relative to the home
	Archive  *RecipeArchive // nil: nothing to unpack
	Steps    []RecipeStep
}

// RecipeResult is how a run went: the step that failed (-1: none), its
// exit code, and the end of the output of every step.
type RecipeResult struct {
	FailedStep int
	ExitCode   int
	Output     string
}

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CheckRecipeArchive checks a pinned download.
func CheckRecipeArchive(a RecipeArchive) error {
	u, err := url.Parse(a.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return invalid("archive %q: an https URL", a.URL)
	}
	if !sha256Re.MatchString(a.SHA256) {
		return invalid("archive %q: a SHA-256 of 64 hex digits", a.URL)
	}
	if archiveKind(u.Path) == "" {
		return invalid("archive %q: a .tar.gz, .tar.bz2 or .zip", a.URL)
	}
	if a.Strip < 0 || a.Strip > 3 {
		return invalid("archive strip %d: 0 to 3", a.Strip)
	}
	return nil
}

// CheckRecipeSteps checks steps (the panel uses it too).
func CheckRecipeSteps(steps []RecipeStep) error {
	if len(steps) > RecipeMaxSteps {
		return invalid("at most %d steps", RecipeMaxSteps)
	}
	for i, s := range steps {
		if s.WritePath != "" {
			if len(s.Argv) != 0 || s.Stdin != "" || len(s.WriteContent) > RecipeMaxFile || strings.ContainsRune(s.WriteContent, 0) {
				return invalid("step %d: a file to write has no command, and a content of at most %d bytes", i+1, RecipeMaxFile)
			}
			if err := checkAppPath(s.WritePath, "file"); err != nil {
				return invalid("step %d: %v", i+1, err)
			}
			if m := s.WriteMode; m != 0o600 && m != 0o640 && m != 0o644 {
				return invalid("step %d: a file mode of 0600, 0640 or 0644", i+1)
			}
			continue
		}
		if len(s.Argv) == 0 || len(s.Argv) > RecipeMaxArgs {
			return invalid("step %d: 1 to %d arguments", i+1, RecipeMaxArgs)
		}
		if _, ok := RecipeTools[s.Argv[0]]; !ok {
			return invalid("step %d: %q is not a tool recipes may run", i+1, s.Argv[0])
		}
		for _, a := range s.Argv[1:] {
			if len(a) > RecipeMaxArg || strings.ContainsAny(a, "\x00\r\n") {
				return invalid("step %d: an argument is too long or has a line break", i+1)
			}
			if strings.HasPrefix(a, "$") { // systemd-run, which runs the step, would take it for a variable
				return invalid("step %d: an argument may not start with $", i+1)
			}
		}
		if len(s.Stdin) > RecipeMaxArg || strings.ContainsRune(s.Stdin, 0) {
			return invalid("step %d: standard input too long", i+1)
		}
	}
	return nil
}

// checkRecipeFolder checks a folder below the home ("" is not allowed: an
// app never takes the home itself).
func checkRecipeFolder(folder string) error {
	return checkAppPath(folder, "folder")
}

// RecipeCache returns where an archive is kept.
func (a *Accounts) recipeCache() string {
	if a.RecipeCacheDir != "" {
		return a.RecipeCacheDir
	}
	return RecipeCacheDir
}

// fetchArchive returns the path of a checked copy of the archive,
// downloading it when the cache has none.
func (a *Accounts) fetchArchive(ctx context.Context, ar RecipeArchive) (string, error) {
	dir := a.recipeCache()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, ar.SHA256+".tar.gz")
	if sum, err := fileSHA256(dst); err == nil && sum == ar.SHA256 {
		return dst, nil
	}
	_ = os.Remove(dst)
	dctx, cancel := context.WithTimeout(ctx, recipeDownloadMax)
	defer cancel()
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, ar.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "XCP app installer")
	// Some servers label a .tar.gz as gzip encoding; without this Go would unpack it on the way.
	req.Header.Set("Accept-Encoding", "identity")
	client := a.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", ar.URL, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", ar.URL, res.Status)
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(res.Body, RecipeMaxArchive+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download %s: %w", ar.URL, err)
	}
	if n > RecipeMaxArchive {
		return "", fmt.Errorf("download %s: bigger than %d MB", ar.URL, RecipeMaxArchive>>20)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != ar.SHA256 {
		return "", invalid("download %s: SHA-256 %s, the recipe pins %s", ar.URL, got, ar.SHA256)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// prepareFolder makes an install folder (as the account) and checks that
// it is empty but for XCP's placeholder page, which it removes.
func (a *Accounts) prepareFolder(ctx context.Context, username, folder string) error {
	home := filepath.Join(a.HomesRoot, username)
	root, err := fsx.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	ents, err := root.ReadDir(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		res, err := a.runAsUser(ctx, username, "", []string{"/usr/bin/mkdir", "-p", "--", folder}, nil, time.Minute)
		if err != nil {
			return err
		}
		if res.ExitCode != 0 {
			return invalid("folder %s cannot be made: %s", folder, strings.TrimSpace(res.Output))
		}
		return nil
	case err != nil:
		return err
	}
	return clearPlaceholder(root, folder, ents)
}

// clearPlaceholder refuses a folder with files in it, but for XCP's placeholder page, which it removes.
func clearPlaceholder(root *fsx.Root, folder string, ents []fs.DirEntry) error {
	for _, e := range ents {
		if e.Type().IsRegular() && e.Name() == "index.html" {
			rel := path.Join(folder, e.Name())
			if data, err := root.ReadFile(rel, 1024); err == nil && strings.Contains(string(data), "is hosted with XCP.") {
				continue
			}
		}
		return invalid("folder ~/%s is not empty: install into an empty folder", folder)
	}
	for _, e := range ents {
		_ = root.Remove(path.Join(folder, e.Name()))
	}
	return nil
}

// RunRecipe unpacks an archive into an empty folder (when given) and runs
// the steps, stopping at the first that fails.
func (a *Accounts) RunRecipe(ctx context.Context, r RecipeRun) (RecipeResult, error) {
	if err := errors.Join(checkPGAccountName(r.Username), checkRecipeFolder(r.Folder), CheckRecipeSteps(r.Steps)); err != nil {
		return RecipeResult{}, err
	}
	if err := ourUser(r.Username); err != nil {
		return RecipeResult{}, err
	}
	out := RecipeResult{FailedStep: -1}
	var log strings.Builder
	if r.Archive != nil {
		if err := CheckRecipeArchive(*r.Archive); err != nil {
			return out, err
		}
		if err := a.prepareFolder(ctx, r.Username, r.Folder); err != nil {
			return out, err
		}
		file, err := a.fetchArchive(ctx, *r.Archive)
		if err != nil {
			return out, err
		}
		u, _ := url.Parse(r.Archive.URL) // checked above
		f, gunzip, err := plainTar(file, archiveKind(u.Path))
		if err != nil {
			return out, err
		}
		argv := []string{TarPath, "--extract", "--file=-", "--no-same-owner", "--no-same-permissions", "--strip-components=" + strconv.Itoa(r.Archive.Strip)}
		if gunzip {
			argv = append(argv, "--gzip")
		}
		res, err := a.runAsUserStdin(ctx, r.Username, r.Folder, argv, f, RecipeStepTime)
		f.Close()
		if err != nil {
			return out, err
		}
		if res.ExitCode != 0 {
			return RecipeResult{FailedStep: 0, ExitCode: res.ExitCode, Output: "unpack: " + res.Output}, nil
		}
		log.WriteString("unpacked " + path.Base(r.Archive.URL) + "\n")
	}
	for i, s := range r.Steps {
		if s.WritePath != "" {
			code, output, err := a.writeRecipeFile(ctx, r, s)
			if err != nil {
				return out, err
			}
			log.WriteString("write " + s.WritePath + "\n")
			if code != 0 {
				out.FailedStep, out.ExitCode = i+1, code
				log.WriteString(output)
				break
			}
			continue
		}
		bin := RecipeTools[s.Argv[0]]
		if _, err := os.Stat(bin); err != nil {
			return out, fmt.Errorf("%w: %s", ErrNotInstalled, bin)
		}
		argv := append([]string{bin}, s.Argv[1:]...)
		var stdin io.Reader
		if s.Stdin != "" {
			stdin = strings.NewReader(s.Stdin + "\n")
		}
		res, err := a.runAsUserStdin(ctx, r.Username, r.Folder, argv, stdin, RecipeStepTime)
		if err != nil {
			return out, err
		}
		log.WriteString("$ " + strings.Join(s.Argv[:min(len(s.Argv), 3)], " ") + "\n" + res.Output)
		if res.ExitCode != 0 {
			out.FailedStep, out.ExitCode = i+1, res.ExitCode
			break
		}
	}
	out.Output = tailBytes(log.String(), toolOutput)
	return out, nil
}

// ClearFolder deletes everything in a folder of the home, as the account.
func (a *Accounts) ClearFolder(ctx context.Context, username, folder string) error {
	if err := errors.Join(checkPGAccountName(username), checkRecipeFolder(folder)); err != nil {
		return err
	}
	// Apps leave folders read-only (Drupal's sites/default is 0555), and nothing in them can be deleted until the account may write there.
	// find does not follow symbolic links, so only the account's own folders change; a failure shows in the delete below.
	_, err := a.runAsUser(ctx, username, folder, []string{FindPath, ".", "-mindepth", "1", "-type", "d", "!", "-perm", "-u+w", "-exec", ChmodPath, "u+w", "{}", "+"}, nil, RecipeStepTime)
	if errors.Is(err, ErrInvalidRequest) && strings.Contains(err.Error(), "does not exist") {
		return nil // gone already
	}
	res, err := a.runAsUser(ctx, username, folder, []string{FindPath, ".", "-mindepth", "1", "-delete"}, nil, RecipeStepTime)
	if errors.Is(err, ErrInvalidRequest) && strings.Contains(err.Error(), "does not exist") {
		return nil // gone already
	}
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("empty ~/%s: %s", folder, strings.TrimSpace(res.Output))
	}
	return nil
}

// writeRecipeFile writes a file of a recipe as the account: its folder is made, dd takes the content on standard input (so it is on no command
// line and in no log) and chmod sets the mode. It returns the exit code of the first command that failed.
func (a *Accounts) writeRecipeFile(ctx context.Context, r RecipeRun, s RecipeStep) (int, string, error) {
	if dir := path.Dir(s.WritePath); dir != "." {
		res, err := a.runAsUserStdin(ctx, r.Username, r.Folder, []string{InstallPath, "-d", "--", dir}, nil, RecipeStepTime)
		if err != nil || res.ExitCode != 0 {
			return res.ExitCode, res.Output, err
		}
	}
	res, err := a.runAsUserStdin(ctx, r.Username, r.Folder, []string{DDPath, "of=" + s.WritePath, "status=none"}, strings.NewReader(s.WriteContent), RecipeStepTime)
	if err != nil || res.ExitCode != 0 {
		return res.ExitCode, res.Output, err
	}
	res, err = a.runAsUserStdin(ctx, r.Username, r.Folder, []string{ChmodPath, strconv.FormatUint(uint64(s.WriteMode), 8), "--", s.WritePath}, nil, RecipeStepTime)
	return res.ExitCode, res.Output, err
}
