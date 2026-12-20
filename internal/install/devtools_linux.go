package install

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/execx"
)

// WP-CLI (USR-APP-07) is not in Ubuntu's archive: the installer takes the
// pinned release from GitHub and checks it against the SHA-512 the project
// publishes next to it (ADR-0056). Composer comes from Ubuntu.
var wpCLI = struct{ Version, URL, SumURL string }{
	Version: "2.12.0",
	URL:     "https://github.com/wp-cli/wp-cli/releases/download/v2.12.0/wp-cli-2.12.0.phar",
	SumURL:  "https://github.com/wp-cli/wp-cli/releases/download/v2.12.0/wp-cli-2.12.0.phar.sha512",
}

const (
	wpCLIVersionFile = "/usr/local/share/xcp/wp-cli.version"
	wpCLIMaxBytes    = 16 << 20
)

// installDevTools installs Composer and WP-CLI when missing; a failure is
// reported but does not stop the installation: the panel says the tool is
// not installed.
func (s *LinuxSystem) installDevTools(ctx context.Context) {
	if _, err := os.Stat(agent.ComposerPath); err != nil && s.rhel { // EPEL has it (ADR-0167)
		if err := s.dnf(ctx, true, "composer"); err != nil {
			fmt.Fprintf(os.Stderr, "warning: Composer was not installed: %v\n", err)
		}
	} else if err != nil {
		env := append(slices.Clone(execx.SafeEnv), "DEBIAN_FRONTEND=noninteractive")
		if _, err := s.run.Run(ctx, execx.Cmd{
			Path: aptGetPath, Args: []string{"-o", "DPkg::Lock::Timeout=600", "install", "-y", "-q", "--no-install-recommends", "composer"},
			Env: env, Timeout: 20 * time.Minute,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: Composer was not installed: %v\n", err)
		}
	}
	if b, err := os.ReadFile(wpCLIVersionFile); err == nil && strings.TrimSpace(string(b)) == wpCLI.Version {
		if _, err := os.Stat(agent.WPCLIPath); err == nil {
			return
		}
	}
	if err := s.installWPCLI(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "warning: WP-CLI was not installed: %v\n", err)
	}
}

func (s *LinuxSystem) installWPCLI(ctx context.Context) error {
	phar, err := s.Download(ctx, wpCLI.URL, wpCLIMaxBytes)
	if err != nil {
		return err
	}
	sumText, err := s.Download(ctx, wpCLI.SumURL, 4096)
	if err != nil {
		return err
	}
	want := strings.ToLower(strings.Fields(string(bytes.TrimSpace(sumText)) + " x")[0])
	sum := sha512.Sum512(phar)
	if got := hex.EncodeToString(sum[:]); got != want {
		return fmt.Errorf("the download has SHA-512 %s, the release says %s", got, want)
	}
	if !bytes.HasPrefix(phar, []byte("#!/usr/bin/env php")) {
		return fmt.Errorf("the download is not a PHP archive")
	}
	if err := os.MkdirAll(filepath.Dir(agent.WPCLIPath), 0o755); err != nil { //nolint:gosec // G301: /usr/local/bin
		return err
	}
	tmp := agent.WPCLIPath + ".new"
	if err := os.WriteFile(tmp, phar, 0o755); err != nil { //nolint:forbidigo,gosec // G306: a program everyone runs
		return err
	}
	if err := os.Rename(tmp, agent.WPCLIPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(wpCLIVersionFile), 0o755); err != nil { //nolint:gosec // G301: see above
		return err
	}
	return os.WriteFile(wpCLIVersionFile, []byte(wpCLI.Version+"\n"), 0o644) //nolint:forbidigo,gosec // G306: a version note
}
