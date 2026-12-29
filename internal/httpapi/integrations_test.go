package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

func TestDownloadIntegration(t *testing.T) {
	h := newHarness(t)
	for name, role := range map[string]string{"rs1": store.RoleReseller, "alice": store.RoleUser} {
		if _, err := h.auth.CreateLogin(context.Background(), auth.Client{}, nil, auth.NewLogin{Username: name, Password: rootPW, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	b, user := h.browser(), h.browser()
	b.login("rs1", rootPW) // a reseller connects its own billing system
	user.login("alice", rootPW)
	for id, file := range map[string]string{"whmcs": "modules/servers/xcp/xcp.php", "fossbilling": "library/Server/Manager/Xcp.php"} {
		resp := b.do("GET", "/integrations/"+id+"/download", nil)
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if resp.StatusCode != 200 || err != nil {
			t.Fatalf("%s: %d %v", id, resp.StatusCode, err)
		}
		for _, name := range []string{file, "README.md"} {
			if f, err := zr.Open(name); err != nil {
				t.Errorf("%s: %s: %v", id, name, err)
			} else {
				f.Close()
			}
		}
	}
	wantProblem(t, b.do("GET", "/integrations/embed.go/download", nil), 404, "not_found")
	wantProblem(t, user.do("GET", "/integrations/whmcs/download", nil), 403, "forbidden")
}
