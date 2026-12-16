package agentrpc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func TestACMEChallengePublishAndRemove(t *testing.T) {
	dir := t.TempDir()
	s := &Server{ChallengeDir: dir}
	ctx := context.Background()
	tok := "abcdefghijklmnop1234-_XYZ"
	if _, err := s.ACMEChallengePut(ctx, &agentv1.ACMEChallengePutRequest{Token: tok, Body: tok + ".thumbprint"}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, tok))
	if err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644) {
		t.Fatalf("%v %v", fi, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, tok)); string(b) != tok+".thumbprint" {
		t.Fatalf("%q", b)
	}
	for _, bad := range []string{"../escape-token-xxxx", "short", "has/slash/in-the-token-xx", ".hidden-token-xxxxxxxx", ""} {
		if _, err := s.ACMEChallengePut(ctx, &agentv1.ACMEChallengePutRequest{Token: bad, Body: "x"}); err == nil {
			t.Errorf("token %q accepted", bad)
		}
		if _, err := s.ACMEChallengeRemove(ctx, &agentv1.ACMEChallengeRemoveRequest{Token: bad}); err == nil {
			t.Errorf("remove of %q accepted", bad)
		}
	}
	if _, err := s.ACMEChallengePut(ctx, &agentv1.ACMEChallengePutRequest{Token: tok}); err == nil {
		t.Error("an empty body was accepted")
	}
	if _, err := s.ACMEChallengePut(ctx, &agentv1.ACMEChallengePutRequest{Token: tok, Body: string(make([]byte, 5000))}); err == nil {
		t.Error("a 5000 byte body was accepted")
	}
	if entries, _ := os.ReadDir(filepath.Dir(dir)); len(entries) != 1 {
		t.Errorf("something was written next to the folder: %v", entries)
	}
	for range 2 { // removing twice is fine
		if _, err := s.ACMEChallengeRemove(ctx, &agentv1.ACMEChallengeRemoveRequest{Token: tok}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, tok)); err == nil {
		t.Fatal("the answer is still there")
	}
	if _, err := (&Server{ChallengeDir: filepath.Join(dir, "missing")}).ACMEChallengePut(ctx, &agentv1.ACMEChallengePutRequest{Token: tok, Body: "x"}); err == nil {
		t.Error("a missing folder is not an error")
	}
}
