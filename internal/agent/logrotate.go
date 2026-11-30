package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Log rotation (ADM-WEB-08): XCP owns the logrotate files of the sites' logs,
// the FTP transfer log and the mail logs, and a journald drop-in for the
// journal (the panel, the agent and every service log there).
const (
	LogrotateDir      = "/etc/logrotate.d"
	JournaldConfDir   = "/etc/systemd/journald.conf.d"
	journaldService   = "systemd-journald.service"
	SiteLogrotateName = "xcp-sites"
	FTPLogrotateName  = "xcp-pure-ftpd"
	MailLogrotateName = "xcp-mail"
	rsyslogLogrotate  = "rsyslog"
	SiteLogGlob       = "/var/log/apache2/xcp/*.log"
	RsyslogRotate     = "/usr/lib/rsyslog/rsyslog-rotate"
	maxLogKeep        = 365
	maxLogSizeMB      = 100000
	maxJournalDays    = 3650
)

// MailLogs are the mail logs rsyslog writes.
var MailLogs = []string{"/var/log/mail.log", "/var/log/mail.err"}

// LogRotate is how one kind of log is rotated.
type LogRotate struct {
	Frequency string // daily, weekly or monthly
	Keep      int    // rotated copies kept
	Compress  bool   // gzip the copies (but the newest)
	MaxSizeMB int    // rotate sooner once the log is bigger; 0: no limit
}

// LogRotation is every kind XCP rotates, and the journal's limits.
type LogRotation struct {
	Web, FTP, Mail LogRotate
	JournalMaxMB   int // 0: journald's default (10% of the file system, at most 4 GB)
	JournalDays    int // 0: no age limit
}

// DefaultLogRotation is what xcp-install sets up (and Ubuntu, for mail).
var DefaultLogRotation = LogRotation{
	Web:  LogRotate{Frequency: "daily", Keep: 14, Compress: true},
	FTP:  LogRotate{Frequency: "weekly", Keep: 8, Compress: true},
	Mail: LogRotate{Frequency: "weekly", Keep: 4, Compress: true},
}

// CheckLogRotation validates the settings (the panel uses it too).
func CheckLogRotation(r LogRotation) error {
	for name, l := range map[string]LogRotate{"web": r.Web, "ftp": r.FTP, "mail": r.Mail} {
		switch {
		case l.Frequency != "daily" && l.Frequency != "weekly" && l.Frequency != "monthly":
			return invalid("%s logs rotate daily, weekly or monthly", name)
		case l.Keep < 1 || l.Keep > maxLogKeep:
			return invalid("%s logs keep 1 to %d copies", name, maxLogKeep)
		case l.MaxSizeMB < 0 || l.MaxSizeMB > maxLogSizeMB:
			return invalid("the size limit of %s logs is 0 (none) to %d MB", name, maxLogSizeMB)
		}
	}
	switch {
	case r.JournalMaxMB != 0 && (r.JournalMaxMB < 50 || r.JournalMaxMB > maxLogSizeMB):
		return invalid("the journal may use 0 (the default) or 50 to %d MB", maxLogSizeMB)
	case r.JournalDays < 0 || r.JournalDays > maxJournalDays:
		return invalid("the journal keeps entries 0 (no limit) to %d days", maxJournalDays)
	}
	return nil
}

// options renders the shared lines of a logrotate block.
func (l LogRotate) options() string {
	var b strings.Builder
	fmt.Fprintf(&b, "\t%s\n\tmissingok\n\trotate %d\n", l.Frequency, l.Keep)
	if l.MaxSizeMB > 0 {
		fmt.Fprintf(&b, "\tmaxsize %dM\n", l.MaxSizeMB)
	}
	if l.Compress {
		b.WriteString("\tcompress\n\tdelaycompress\n")
	}
	b.WriteString("\tnotifempty\n")
	return b.String()
}

const logrotateHead = "# Managed by XCP (ADR-0012, ADM-WEB-08). Changes are overwritten.\n"

// RenderSiteLogrotate renders the sites' logrotate file: Apache reopens its
// logs on reload.
func RenderSiteLogrotate(l LogRotate) string {
	return logrotateHead + SiteLogGlob + " {\n" + l.options() +
		"\tcreate 640 root adm\n\tsharedscripts\n\tpostrotate\n" +
		"\t\tif pgrep -f ^/usr/sbin/apache2 > /dev/null; then\n" +
		"\t\t\tinvoke-rc.d apache2 reload 2>&1 | logger -t apache2.logrotate\n" +
		"\t\tfi\n\tendscript\n}\n"
}

// RenderFTPLogrotate renders the FTP transfer log's: rotated in place, as
// restarting Pure-FTPd would end its sessions.
func RenderFTPLogrotate(l LogRotate) string {
	return logrotateHead + FTPXferLog + " {\n" + l.options() + "\tcopytruncate\n}\n"
}

// RenderMailLogrotate renders the mail logs': rsyslog reopens them.
func RenderMailLogrotate(l LogRotate) string {
	return logrotateHead + strings.Join(MailLogs, "\n") + "\n{\n" + l.options() +
		"\tsharedscripts\n\tpostrotate\n\t\t" + RsyslogRotate + "\n\tendscript\n}\n"
}

func renderJournald(r LogRotation) string {
	if r.JournalMaxMB == 0 && r.JournalDays == 0 {
		return ""
	}
	s := "# Managed by XCP (ADM-WEB-08). Changes are overwritten.\n[Journal]\n"
	if r.JournalMaxMB > 0 {
		s += fmt.Sprintf("SystemMaxUse=%dM\n", r.JournalMaxMB)
	}
	if r.JournalDays > 0 {
		s += fmt.Sprintf("MaxRetentionSec=%dday\n", r.JournalDays)
	}
	return s
}

func (h *HostConfig) logrotateDir() string {
	if h.LogrotateDir != "" {
		return h.LogrotateDir
	}
	return LogrotateDir
}

func (h *HostConfig) journaldDir() string {
	if h.JournaldDir != "" {
		return h.JournaldDir
	}
	return JournaldConfDir
}

// withoutMailLogs removes the mail logs from rsyslog's logrotate file, so
// that XCP's file is the only one that rotates them (logrotate refuses a
// log named twice).
func withoutMailLogs(s string) (string, bool) {
	lines := strings.SplitAfter(s, "\n")
	out := lines[:0]
	changed := false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if slices.Contains(MailLogs, t) {
			changed = true
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, ""), changed
}

// SetLogRotation writes the logrotate files and the journald drop-in;
// journald restarts when its limits changed.
func (h *HostConfig) SetLogRotation(ctx context.Context, r LogRotation) (bool, error) {
	if err := CheckLogRotation(r); err != nil {
		return false, err
	}
	dir := h.logrotateDir()
	changed := false
	for name, content := range map[string]string{
		SiteLogrotateName: RenderSiteLogrotate(r.Web),
		FTPLogrotateName:  RenderFTPLogrotate(r.FTP),
		MailLogrotateName: RenderMailLogrotate(r.Mail),
	} {
		c, err := writeFile(dir, name, content, 0o644, "")
		if err != nil {
			return changed, err
		}
		changed = changed || c
	}
	rs := filepath.Join(dir, rsyslogLogrotate)
	if b, err := os.ReadFile(rs); err == nil { //nolint:gosec // G304: a fixed system file
		if s, ok := withoutMailLogs(string(b)); ok {
			if _, err := writeFile(dir, rsyslogLogrotate, s, 0o644, ""); err != nil {
				return changed, err
			}
			changed = true
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return changed, err
	}
	c, err := h.dropIn(ctx, h.journaldDir(), renderJournald(r), journaldService)
	return changed || c, err
}
