package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetLogRotation(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("writes files owned by root")
	}
	dir := t.TempDir()
	lr, jd := filepath.Join(dir, "logrotate.d"), filepath.Join(dir, "journald.conf.d")
	if err := os.Mkdir(lr, 0o755); err != nil {
		t.Fatal(err)
	}
	rsyslog := "/var/log/syslog\n/var/log/mail.log\n/var/log/kern.log\n{\n\trotate 4\n\tweekly\n}\n"
	if err := os.WriteFile(filepath.Join(lr, "rsyslog"), []byte(rsyslog), 0o644); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	h := &HostConfig{LogrotateDir: lr, JournaldDir: jd}
	r := DefaultLogRotation
	r.Mail = LogRotate{Frequency: "daily", Keep: 30, Compress: true}
	r.JournalMaxMB, r.JournalDays = 500, 90
	if changed, err := h.SetLogRotation(context.Background(), r); err != nil || !changed {
		t.Fatalf("set: %v %v", changed, err)
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	if got := read(filepath.Join(lr, "rsyslog")); got != "/var/log/syslog\n/var/log/kern.log\n{\n\trotate 4\n\tweekly\n}\n" {
		t.Errorf("rsyslog:\n%s", got)
	}
	if got := read(filepath.Join(lr, MailLogrotateName)); !strings.Contains(got, "/var/log/mail.log\n/var/log/mail.err\n{\n\tdaily\n\tmissingok\n\trotate 30\n") || !strings.Contains(got, RsyslogRotate) {
		t.Errorf("mail:\n%s", got)
	}
	if got := read(filepath.Join(jd, "xcp.conf")); !strings.Contains(got, "SystemMaxUse=500M\nMaxRetentionSec=90day\n") {
		t.Errorf("journald:\n%s", got)
	}
	if changed, err := h.SetLogRotation(context.Background(), r); err != nil || changed {
		t.Errorf("again: %v %v", changed, err)
	}
	r.JournalMaxMB, r.JournalDays = 0, 0
	if _, err := h.SetLogRotation(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(jd, "xcp.conf")); !os.IsNotExist(err) {
		t.Error("the journald drop-in is still there")
	}
}
