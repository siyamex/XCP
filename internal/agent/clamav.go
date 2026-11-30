package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ClamAV (ADM-MAIL-06): xcp-install installs it switched off; the admin
// turns it on in the mail settings. Rspamd then has clamd scan every
// message and refuses mail with a virus. Until freshclam has the first
// signatures clamd does not start, and Rspamd lets mail through unscanned
// (it fails open: a broken scanner must not stop mail).
const (
	ClamdBin        = "/usr/sbin/clamd"
	ClamDBDir       = "/var/lib/clamav"
	ClamdSocket     = "/var/run/clamav/clamd.ctl"
	ClamdUnit       = "clamav-daemon.service"
	FreshclamUnit   = "clamav-freshclam.service"
	ClamdPathUnit   = "xcp-clamd.path" // starts clamd once the signatures are there
	clamMinMemoryMB = 1900             // clamd holds about 1 GB of signatures
)

// RenderAntivirus renders Rspamd's antivirus.conf.
func RenderAntivirus(on bool) string {
	if !on {
		return "# Managed by XCP (ADM-MAIL-06): antivirus is off.\n"
	}
	return `# Managed by XCP (ADM-MAIL-06). Changes are overwritten.
clamav {
  type = "clamav";
  servers = "` + ClamdSocket + `";
  action = "reject";
  message = "${SCANNER}: virus found: ${VIRUS}";
  scan_mime_parts = true;
  scan_text_mime = false;
  scan_image_mime = false;
  symbol = "CLAM_VIRUS";
  log_clean = false;
  max_size = 26214400;
}
`
}

// ClamAVStatus is the scanner's state.
type ClamAVStatus struct {
	Installed  bool
	Running    bool // clamd is up
	Updater    bool // freshclam is up
	Version    int  // of the daily signatures; 0: none yet
	Signatures int
	Updated    time.Time // when the daily signatures were last written
}

func (m *Mail) clamdBin() string {
	if m.ClamdBin != "" {
		return m.ClamdBin
	}
	return ClamdBin
}

func (m *Mail) clamDBDir() string {
	if m.ClamDBDir != "" {
		return m.ClamDBDir
	}
	return ClamDBDir
}

// clamDB reads the header of the daily signatures: "ClamAV-VDB:<date>:
// <version>:<signatures>:..."; ok also needs the main signatures, as clamd
// does.
func (m *Mail) clamDB() (version, sigs int, updated time.Time, ok bool) {
	main, _ := filepath.Glob(filepath.Join(m.clamDBDir(), "main.c[vl]d"))
	for _, name := range []string{"daily.cld", "daily.cvd"} {
		f, err := os.Open(filepath.Join(m.clamDBDir(), name)) //nolint:gosec // G304: a fixed folder
		if err != nil {
			continue
		}
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		fi, serr := f.Stat()
		f.Close()
		parts := strings.Split(string(bytes.TrimRight(head[:n], "\x00 ")), ":")
		if len(parts) < 4 || parts[0] != "ClamAV-VDB" || serr != nil {
			continue
		}
		version, _ = strconv.Atoi(parts[2])
		sigs, _ = strconv.Atoi(parts[3])
		return version, sigs, fi.ModTime().UTC(), len(main) > 0
	}
	return 0, 0, time.Time{}, false
}

// clamServices starts or stops ClamAV with the setting. clamd starts once
// freshclam has the signatures (ClamAVStatus starts it then).
func (m *Mail) clamServices(ctx context.Context, on bool) error {
	if !on {
		if _, err := os.Stat(m.clamdBin()); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		for _, u := range []string{ClamdPathUnit, ClamdUnit, FreshclamUnit} {
			if err := m.Services.Do(ctx, u, ActionDisable); err != nil {
				return err
			}
			if err := m.Services.Do(ctx, u, ActionStop); err != nil {
				return err
			}
		}
		return nil
	}
	for _, u := range []string{FreshclamUnit, ClamdUnit, ClamdPathUnit} {
		if err := m.Services.Do(ctx, u, ActionEnable); err != nil {
			return err
		}
	}
	for _, u := range []string{FreshclamUnit, ClamdPathUnit} {
		if err := m.Services.Do(ctx, u, ActionStart); err != nil {
			return err
		}
	}
	if _, _, _, ok := m.clamDB(); ok {
		return m.Services.Do(ctx, ClamdUnit, ActionStart)
	}
	return nil
}

// checkClamAV refuses to turn ClamAV on where it is not installed or the
// server has too little memory for it.
func (m *Mail) checkClamAV(s MailSettings) error {
	if !s.Antivirus {
		return nil
	}
	if _, err := os.Stat(m.clamdBin()); errors.Is(err, fs.ErrNotExist) {
		return invalid("ClamAV is not installed: run xcp-install again")
	}
	if mem := MemTotalMB(); mem > 0 && mem < clamMinMemoryMB {
		return invalid("ClamAV needs about 1 GB of memory for itself: this server has %d MB", mem)
	}
	return nil
}

// ClamAVStatus reports the scanner's state; when it is on and the first
// signatures have come, it starts clamd.
func (m *Mail) ClamAVStatus(ctx context.Context) (ClamAVStatus, error) {
	var st ClamAVStatus
	if _, err := os.Stat(m.clamdBin()); errors.Is(err, fs.ErrNotExist) {
		return st, nil // not installed
	} else if err != nil {
		return st, err
	}
	st.Installed = true
	var ready bool
	st.Version, st.Signatures, st.Updated, ready = m.clamDB()
	clamd, err := m.Services.Status(ctx, ClamdUnit)
	if err != nil {
		return st, err
	}
	fresh, err := m.Services.Status(ctx, FreshclamUnit)
	if err != nil {
		return st, err
	}
	st.Running, st.Updater = clamd.ActiveState == "active", fresh.ActiveState == "active"
	// A backup for the path unit; clamd loads the signatures for a while,
	// and Rspamd lets mail through meanwhile.
	if clamd.Enabled && !st.Running && ready && clamd.ActiveState != "activating" {
		_ = m.Services.Do(ctx, ClamdUnit, ActionStart)
	}
	return st, nil
}
