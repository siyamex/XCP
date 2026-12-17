package agentrpc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

func archiveServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	md := filepath.Join(dir, "archives", "prototype", "news@example.com")
	for _, sub := range []string{"new", "cur", "tmp"} {
		if err := os.MkdirAll(filepath.Join(md, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return &Server{MailmanDir: dir}, md
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(content, "\n", "\r\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestListArchiveReadsTheMaildir(t *testing.T) {
	s, md := archiveServer(t)
	ctx := context.Background()
	flags := ":2,S" // Mailman marks a message it has seen; a colon in a name is a data stream on Windows
	if runtime.GOOS == "windows" {
		flags = ""
	}
	put(t, filepath.Join(md, "cur", "1767225600.M1P1Q1.host"+flags), "From: Alice <alice@example.org>\nSubject: First post\nDate: Thu, 01 Jan 2026 00:00:00 +0000\n\nHello list.\n")
	put(t, filepath.Join(md, "new", "1767312000.M2P1Q2.host"), "From: =?utf-8?q?Bj=C3=B6rn?= <bjorn@example.org>\nSubject: =?iso-8859-1?q?Caf=E9?=\n"+
		"Date: Fri, 02 Jan 2026 00:00:00 +0000\nMIME-Version: 1.0\nContent-Type: multipart/alternative; boundary=XX\n\n"+
		"--XX\nContent-Type: text/plain; charset=utf-8\nContent-Transfer-Encoding: quoted-printable\n\nSm=C3=B8rrebr=C3=B8d is good=\n today.\n"+
		"--XX\nContent-Type: text/html\n\n<p>html</p>\n--XX--\n")
	put(t, filepath.Join(md, "new", "1767398400.M3P1Q3.host"), "From: carol@example.org\nSubject: latin\nContent-Type: text/plain; charset=iso-8859-1\n"+
		"Content-Transfer-Encoding: base64\n\nQ2Fm6SBhdSBsYWl0\n")
	put(t, filepath.Join(md, "new", "bad name!"), "From: x\n\nnot listed\n")

	idx, err := s.ListArchiveIndex(ctx, &agentv1.ListArchiveIndexRequest{List: "news@example.com", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if idx.GetTotal() != 3 || len(idx.GetEntries()) != 2 || idx.GetEntries()[0].GetSubject() != "latin" || idx.GetEntries()[1].GetSubject() != "Café" ||
		idx.GetEntries()[1].GetFrom() != "Björn <bjorn@example.org>" {
		t.Fatalf("index: %v", idx)
	}
	next, _ := s.ListArchiveIndex(ctx, &agentv1.ListArchiveIndexRequest{List: "news@example.com", Offset: 2, Limit: 10})
	if len(next.GetEntries()) != 1 || next.GetEntries()[0].GetKey() != "1767225600.M1P1Q1.host" || next.GetEntries()[0].GetDateUnix() != 1767225600 {
		t.Fatalf("second page: %v", next)
	}

	m, err := s.ListArchiveMessage(ctx, &agentv1.ListArchiveMessageRequest{List: "news@example.com", Key: "1767312000.M2P1Q2.host"})
	if err != nil || !strings.Contains(m.GetText(), "Smørrebrød is good today.") || strings.Contains(m.GetText(), "html") {
		t.Fatalf("multipart: %q %v", m.GetText(), err)
	}
	m, _ = s.ListArchiveMessage(ctx, &agentv1.ListArchiveMessageRequest{List: "news@example.com", Key: "1767398400.M3P1Q3.host"})
	if m.GetText() != "Café au lait" {
		t.Fatalf("base64 latin-1: %q", m.GetText())
	}

	put(t, filepath.Join(md, "new", "1767484800.M4P1Q4.host"), "From: big@example.org\nSubject: big\n\n"+strings.Repeat("a", archiveText+10)+"\n")
	m, _ = s.ListArchiveMessage(ctx, &agentv1.ListArchiveMessageRequest{List: "news@example.com", Key: "1767484800.M4P1Q4.host"})
	if !m.GetTruncated() || len(m.GetText()) != archiveText {
		t.Fatalf("a long message is cut at %d: %d %v", archiveText, len(m.GetText()), m.GetTruncated())
	}

	for _, req := range []*agentv1.ListArchiveMessageRequest{
		{List: "news@example.com", Key: "../../x"}, {List: "../etc@x", Key: "1"}, {List: "News@example.com", Key: "1"},
	} {
		if _, err := s.ListArchiveMessage(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%v: %v, want InvalidArgument", req, err)
		}
	}
	if _, err := s.ListArchiveMessage(ctx, &agentv1.ListArchiveMessageRequest{List: "news@example.com", Key: "1.M9.host"}); status.Code(err) != codes.NotFound {
		t.Errorf("a missing message: %v", err)
	}
	if idx, err := s.ListArchiveIndex(ctx, &agentv1.ListArchiveIndexRequest{List: "other@example.com", Limit: 5}); err != nil || idx.GetTotal() != 0 {
		t.Errorf("a list without posts: %v %v", idx, err)
	}
	if _, err := s.ListArchiveIndex(ctx, &agentv1.ListArchiveIndexRequest{List: "news@example.com", Limit: 500}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("too large a page: %v", err)
	}
}

// A symlink in the archive (Mailman's user could make one) is never followed: root must not read a file of its choice.
func TestListArchiveFollowsNoSymlink(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("symlinks are refused by openat2 on Linux")
	}
	s, md := archiveServer(t)
	secret := filepath.Join(t.TempDir(), "secret")
	put(t, secret, "From: root\nSubject: secret\n\nthe secret\n")
	if err := os.Symlink(secret, filepath.Join(md, "new", "1767225600.M1P1Q1.host")); err != nil {
		t.Fatal(err)
	}
	if idx, _ := s.ListArchiveIndex(context.Background(), &agentv1.ListArchiveIndexRequest{List: "news@example.com", Limit: 5}); len(idx.GetEntries()) != 0 {
		t.Fatalf("a symlinked message was listed: %v", idx)
	}
	if err := os.RemoveAll(filepath.Join(md, "cur")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(md, "cur")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListArchiveMessage(context.Background(), &agentv1.ListArchiveMessageRequest{List: "news@example.com", Key: "secret"}); err == nil {
		t.Fatal("a message was read through a symlinked folder")
	}
}
