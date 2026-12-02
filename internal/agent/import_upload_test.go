package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestImportUpload(t *testing.T) {
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	id := "01ABCDEFGHJKMNPQRSTVWXYZ00"
	n, err := a.ImportUploadWrite(id, 0, []byte("hello "))
	if err != nil || n != 6 {
		t.Fatal(n, err)
	}
	if n, err := a.ImportUploadWrite(id, 0, []byte("again")); err == nil || n != 6 {
		t.Fatalf("a chunk at the wrong offset: %d %v", n, err)
	}
	if n, err = a.ImportUploadWrite(id, 6, []byte("world")); err != nil || n != 11 {
		t.Fatal(n, err)
	}
	if files, _ := a.ImportFiles(); len(files) != 0 {
		t.Fatalf("a partial upload is listed: %v", files)
	}
	for _, bad := range []string{"../x.tar.gz", "x.zip", ".hidden.tar.gz"} {
		if _, err := a.ImportUploadFinish(id, bad); err == nil {
			t.Errorf("finished as %q", bad)
		}
	}
	if _, err := a.ImportUploadWrite("../../etc", 0, nil); err == nil {
		t.Error("a bad id")
	}
	size, err := a.ImportUploadFinish(id, "cpmove-x.tar.gz")
	if err != nil || size != 11 {
		t.Fatal(size, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cpmove-x.tar.gz")); string(b) != "hello world" {
		t.Fatalf("%q", b)
	}
	// Never over an existing backup.
	_, _ = a.ImportUploadWrite("01ABCDEFGHJKMNPQRSTVWXYZ01", 0, []byte("other"))
	if _, err := a.ImportUploadFinish("01ABCDEFGHJKMNPQRSTVWXYZ01", "cpmove-x.tar.gz"); err == nil {
		t.Error("finished over an existing backup")
	}
	if err := a.ImportUploadAbort("01ABCDEFGHJKMNPQRSTVWXYZ01"); err != nil {
		t.Fatal(err)
	}
	if err := a.ImportDelete("cpmove-x.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("left: %v", left)
	}
}

func TestImportFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("backup bytes"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	a := &Accounts{ImportDir: dir}
	ctx := context.Background()
	if n, err := a.ImportFetch(ctx, srv.URL+"/b.tar.gz", "user.admin.x.tar.gz"); err != nil || n != 12 {
		t.Fatal(n, err)
	}
	if _, err := a.ImportFetch(ctx, srv.URL+"/b.tar.gz", "user.admin.x.tar.gz"); err == nil {
		t.Error("fetched over an existing backup")
	}
	if _, err := a.ImportFetch(ctx, srv.URL+"/missing", "y.tar.gz"); err == nil {
		t.Error("a 404 was saved")
	}
	for _, bad := range []string{"file:///etc/shadow", "ftp://x/y", "gopher://x"} {
		if _, err := a.ImportFetch(ctx, bad, "z.tar.gz"); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("partial files left: %v", left)
	}
}
