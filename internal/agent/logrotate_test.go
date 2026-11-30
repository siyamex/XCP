package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogRotation(t *testing.T) {
	if err := CheckLogRotation(DefaultLogRotation); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LogRotation){
		"frequency": func(r *LogRotation) { r.Web.Frequency = "hourly\n\tpostrotate" },
		"keep":      func(r *LogRotation) { r.FTP.Keep = 0 },
		"size":      func(r *LogRotation) { r.Mail.MaxSizeMB = -1 },
		"journal":   func(r *LogRotation) { r.JournalMaxMB = 10 },
		"days":      func(r *LogRotation) { r.JournalDays = -1 },
	} {
		r := DefaultLogRotation
		change(&r)
		if err := CheckLogRotation(r); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The defaults are what xcp-install wrote before the settings existed.
	web := RenderSiteLogrotate(DefaultLogRotation.Web)
	if !strings.Contains(web, SiteLogGlob+" {\n\tdaily\n\tmissingok\n\trotate 14\n\tcompress\n\tdelaycompress\n\tnotifempty\n\tcreate 640 root adm\n\tsharedscripts\n") {
		t.Errorf("web:\n%s", web)
	}
	ftp := RenderFTPLogrotate(LogRotate{Frequency: "monthly", Keep: 3, MaxSizeMB: 50})
	if !strings.Contains(ftp, "\tmonthly\n\tmissingok\n\trotate 3\n\tmaxsize 50M\n\tnotifempty\n\tcopytruncate\n") || strings.Contains(ftp, "compress") {
		t.Errorf("ftp:\n%s", ftp)
	}
}

const statusAuto = `127.0.0.1
ServerVersion: Apache/2.4.58 (Ubuntu)
ServerMPM: event
Server Built: 2025-08-11T11:10:09
ServerUptimeSeconds: 3725
Total Accesses: 1520
Total kBytes: 20480
ReqPerSec: .408
BytesPerSec: 5630.3
BusyWorkers: 2
IdleWorkers: 48
ConnsTotal: 3
Scoreboard: __W_K_R___C......
`

func TestApacheStatus(t *testing.T) {
	st := parseApacheStatus(statusAuto)
	if !st.Available || st.MPM != "event" || st.Uptime.Seconds() != 3725 || st.TotalAccesses != 1520 || st.TotalKB != 20480 ||
		st.ReqPerSec != 0.408 || st.BusyWorkers != 2 || st.IdleWorkers != 48 || st.Connections != 3 || st.Slots != 17 ||
		st.States["writing"] != 1 || st.States["keepalive"] != 1 || st.States["reading"] != 1 || st.States["closing"] != 1 || st.States["waiting"] != 7 {
		t.Errorf("%+v", st)
	}

	token := strings.Repeat("ab", 16)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(ApacheStatusHeader)
		_, _ = w.Write([]byte(statusAuto))
	}))
	defer srv.Close()
	dir := t.TempDir()
	w := &Web{VhostDir: filepath.Join(dir, "vhosts"), StatusURL: srv.URL}
	if st, err := w.ApacheStatus(context.Background()); err != nil || st.Available {
		t.Errorf("without status.conf: %+v %v", st, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ApacheStatusConf), []byte(RenderApacheStatusConf(token)), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	if st, err := w.ApacheStatus(context.Background()); err != nil || !st.Available || st.BusyWorkers != 2 || got != token {
		t.Errorf("with status.conf: %+v %v (token %q)", st, err, got)
	}
}
