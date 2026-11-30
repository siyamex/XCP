package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type unitServices struct {
	fakeServices
	states map[string]UnitStatus
}

func (u *unitServices) Status(_ context.Context, unit string) (UnitStatus, error) {
	return u.states[unit], nil
}

func TestClamAV(t *testing.T) {
	if !strings.Contains(RenderAntivirus(true), `servers = "/var/run/clamav/clamd.ctl"`) || !strings.Contains(RenderAntivirus(true), `action = "reject"`) {
		t.Errorf("on:\n%s", RenderAntivirus(true))
	}
	if strings.Contains(RenderAntivirus(false), "clamav {") {
		t.Error("off still scans")
	}
	dir := t.TempDir()
	m := &Mail{ClamdBin: filepath.Join(dir, "clamd"), ClamDBDir: dir}
	if err := m.checkClamAV(MailSettings{Antivirus: true}); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("not installed: %v", err)
	}
	if err := m.checkClamAV(MailSettings{}); err != nil {
		t.Errorf("off: %v", err)
	}
	if st, err := m.ClamAVStatus(context.Background()); err != nil || st.Installed {
		t.Errorf("not installed: %+v %v", st, err)
	}
	if err := os.WriteFile(m.ClamdBin, nil, 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	svc := &unitServices{states: map[string]UnitStatus{ClamdUnit: {ActiveState: "inactive", Enabled: true}, FreshclamUnit: {ActiveState: "active", Enabled: true}}}
	m.Services = svc
	ctx := context.Background()
	// No signatures yet: clamd waits.
	if st, _ := m.ClamAVStatus(ctx); !st.Installed || st.Running || !st.Updater || st.Version != 0 || len(svc.did) != 0 {
		t.Errorf("waiting: %+v %v", st, svc.did)
	}
	head := "ClamAV-VDB:30 Nov 2026 04-12 +0000:27500:2070123:90:X:X:raynman:1764476000"
	if err := os.WriteFile(filepath.Join(dir, "daily.cld"), []byte(head+strings.Repeat(" ", 512-len(head))+"body"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	// Daily without main: clamd would skip its start.
	if st, _ := m.ClamAVStatus(ctx); st.Version != 27500 || len(svc.did) != 0 {
		t.Errorf("daily only: %+v %v", st, svc.did)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.cvd"), []byte("x"), 0o600); err != nil { //nolint:forbidigo // test fixture
		t.Fatal(err)
	}
	st, _ := m.ClamAVStatus(ctx)
	if st.Version != 27500 || st.Signatures != 2070123 || st.Updated.IsZero() || st.Running || strings.Join(svc.did, ",") != "start "+ClamdUnit {
		t.Errorf("signatures: %+v %v", st, svc.did)
	}
	svc.did = nil
	if err := m.clamServices(ctx, false); err != nil {
		t.Fatal(err)
	}
	if strings.Join(svc.did, ",") != "disable "+ClamdPathUnit+",stop "+ClamdPathUnit+",disable "+ClamdUnit+",stop "+ClamdUnit+",disable "+FreshclamUnit+",stop "+FreshclamUnit {
		t.Errorf("off: %v", svc.did)
	}
	svc.did = nil
	if err := m.clamServices(ctx, true); err != nil {
		t.Fatal(err)
	}
	if strings.Join(svc.did, ",") != "enable "+FreshclamUnit+",enable "+ClamdUnit+",enable "+ClamdPathUnit+",start "+FreshclamUnit+",start "+ClamdPathUnit+",start "+ClamdUnit {
		t.Errorf("on: %v", svc.did)
	}
}
