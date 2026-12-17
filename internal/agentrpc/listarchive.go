package agentrpc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/fsx"
)

// Mailing list archives (ADR-0158). Mailman's prototype archiver stores every post of a list as a file of a maildir,
// <MailmanDir>/archives/prototype/<name@domain>/{new,cur}. Mailman's user owns that tree, and this runs as root, so every path is resolved
// below the data directory without following a symlink (fsx), and a message file must belong to the same user as its maildir: a hard link
// to someone else's file is not read.

// DefaultMailmanDir is the data directory of Debian's and Ubuntu's mailman3 package.
const DefaultMailmanDir = "/var/lib/mailman3"

const (
	archiveText    = 256 << 10 // the most text of one message sent back
	archiveMaxFile = 32 << 20  // a larger file is not read
	archiveMaxPage = 100
)

var (
	archiveListRe = regexp.MustCompile(`^[a-z0-9._-]{1,40}@[a-z0-9.-]{1,253}$`)
	archiveKeyRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)
)

func (s *Server) mailmanDir() string {
	if s.MailmanDir != "" {
		return s.MailmanDir
	}
	return DefaultMailmanDir
}

// archiveFile is one message of a list's maildir.
type archiveFile struct{ key, rel string }

// archiveFiles lists a list's messages, newest first (a maildir name starts with the time it was stored).
func archiveFiles(root *fsx.Root, list string) ([]archiveFile, error) {
	var out []archiveFile
	for _, sub := range []string{"new", "cur"} {
		dir := path.Join("archives/prototype", list, sub)
		ents, err := root.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if !e.Type().IsRegular() {
				continue
			}
			key, _, _ := strings.Cut(e.Name(), ":") // cur/ names carry flags after a colon
			if archiveKeyRe.MatchString(key) {
				out = append(out, archiveFile{key: key, rel: path.Join(dir, e.Name())})
			}
		}
	}
	slices.SortFunc(out, func(a, b archiveFile) int { return strings.Compare(b.key, a.key) })
	return out, nil
}

// openArchive opens the data directory and checks the list's address.
func (s *Server) openArchive(list string) (*fsx.Root, error) {
	if !archiveListRe.MatchString(list) || strings.Contains(list, "..") {
		return nil, status.Error(codes.InvalidArgument, "a list address, name@domain")
	}
	root, err := fsx.OpenRoot(s.mailmanDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, status.Error(codes.NotFound, "Mailman is not installed")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return root, nil
}

// openMessage opens a message file when it belongs to the owner of the list's maildir and is not too large.
func openMessage(root *fsx.Root, list, rel string) (*os.File, error) {
	dir, err := root.Open(path.Join("archives/prototype", list))
	if err != nil {
		return nil, err
	}
	di, err := dir.Stat()
	_ = dir.Close()
	if err != nil {
		return nil, err
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && (!fi.Mode().IsRegular() || fi.Size() > archiveMaxFile || !sameOwner(di, fi)) {
		err = errors.New("not a message of this archive")
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

var wordDecoder = &mime.WordDecoder{CharsetReader: charsetReader}

// charsetReader turns the charsets mail is mostly in to UTF-8 (the decoder knows UTF-8, US-ASCII and ISO-8859-1 already).
func charsetReader(charset string, r io.Reader) (io.Reader, error) {
	switch strings.ToLower(charset) {
	case "windows-1252", "cp1252", "latin1", "iso-8859-15":
		b, err := io.ReadAll(io.LimitReader(r, archiveText+1))
		return strings.NewReader(latin1(b)), err
	}
	return nil, fmt.Errorf("charset %s", charset)
}

func latin1(b []byte) string {
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

func decodeHeader(v string) string {
	if d, err := wordDecoder.DecodeHeader(v); err == nil {
		v = d
	}
	return strings.ToValidUTF8(v, "�")
}

// entryOf is a message's line in the index: who, when, what. A message without a usable Date has the time it was stored.
func entryOf(key string, h mail.Header) *agentv1.ListArchiveEntry {
	e := &agentv1.ListArchiveEntry{Key: key, From: decodeHeader(h.Get("From")), Subject: decodeHeader(h.Get("Subject"))}
	if t, err := h.Date(); err == nil {
		e.DateUnix = t.Unix()
	} else if secs, _, ok := strings.Cut(key, "."); ok {
		e.DateUnix, _ = strconv.ParseInt(secs, 10, 64)
	}
	return e
}

// plainText finds the first text/plain part of a message (a message with no Content-Type is plain text), decoded to UTF-8, at most
// archiveText bytes; depth bounds nested multiparts.
func plainText(h textproto.MIMEHeader, body io.Reader, depth int) (string, bool, bool) {
	ct := h.Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return "", false, false
	}
	if strings.HasPrefix(mt, "multipart/") {
		if depth >= 4 || params["boundary"] == "" {
			return "", false, false
		}
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				return "", false, false
			}
			if t, cut, ok := plainText(p.Header, p, depth+1); ok {
				return t, cut, true
			}
		}
	}
	if mt != "text/plain" {
		return "", false, false
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	b, _ := io.ReadAll(io.LimitReader(body, archiveText+1))
	cut := len(b) > archiveText
	if cut {
		b = b[:archiveText]
	}
	var text string
	switch cs := strings.ToLower(params["charset"]); {
	case cs == "" || cs == "utf-8" || cs == "us-ascii" || utf8.Valid(b):
		text = string(b)
	case cs == "iso-8859-1" || cs == "windows-1252" || cs == "latin1" || cs == "iso-8859-15":
		text = latin1(b)
	default:
		text = string(b)
	}
	return strings.ToValidUTF8(text, "�"), cut, true
}

// ListArchiveIndex implements agentv1.AgentServiceServer.
func (s *Server) ListArchiveIndex(_ context.Context, req *agentv1.ListArchiveIndexRequest) (*agentv1.ListArchiveIndexResponse, error) {
	limit, offset := int(req.GetLimit()), int(req.GetOffset())
	if limit < 1 || limit > archiveMaxPage || offset < 0 {
		return nil, status.Error(codes.InvalidArgument, "a limit of 1 to 100 and an offset from 0")
	}
	root, err := s.openArchive(req.GetList())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := archiveFiles(root, req.GetList())
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := &agentv1.ListArchiveIndexResponse{Total: int32(len(files))} //nolint:gosec // G115: a maildir of a list, far below 2^31
	for _, af := range files[min(offset, len(files)):min(offset+limit, len(files))] {
		f, err := openMessage(root, req.GetList(), af.rel)
		if err != nil {
			continue // gone since the listing, or not the archive's own file
		}
		m, err := mail.ReadMessage(f)
		if err == nil {
			out.Entries = append(out.Entries, entryOf(af.key, m.Header))
		}
		_ = f.Close()
	}
	return out, nil
}

// ListArchiveMessage implements agentv1.AgentServiceServer.
func (s *Server) ListArchiveMessage(_ context.Context, req *agentv1.ListArchiveMessageRequest) (*agentv1.ListArchiveMessageResponse, error) {
	if !archiveKeyRe.MatchString(req.GetKey()) {
		return nil, status.Error(codes.InvalidArgument, "a message key")
	}
	root, err := s.openArchive(req.GetList())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, err := archiveFiles(root, req.GetList())
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	i := slices.IndexFunc(files, func(a archiveFile) bool { return a.key == req.GetKey() })
	if i < 0 {
		return nil, status.Error(codes.NotFound, "no such message")
	}
	f, err := openMessage(root, req.GetList(), files[i].rel)
	if err != nil {
		return nil, status.Error(codes.NotFound, "no such message")
	}
	defer f.Close()
	m, err := mail.ReadMessage(f)
	if err != nil {
		return nil, status.Error(codes.DataLoss, "the message cannot be read")
	}
	text, cut, _ := plainText(textproto.MIMEHeader(m.Header), m.Body, 0)
	return &agentv1.ListArchiveMessageResponse{Entry: entryOf(req.GetKey(), m.Header), Text: text, Truncated: cut}, nil
}

// fakeArchives is what the Fake serves as list archives: raw messages by list, oldest first.
type fakeArchives struct {
	mu    sync.Mutex
	lists map[string][]string
}

// AddArchiveMessage stores a raw message in a list's archive of the Fake.
func (f *Fake) AddArchiveMessage(list, raw string) {
	f.archives.mu.Lock()
	defer f.archives.mu.Unlock()
	if f.archives.lists == nil {
		f.archives.lists = map[string][]string{}
	}
	f.archives.lists[list] = append(f.archives.lists[list], raw)
}

// fakeKey is the key of the Fake's i-th message: like a maildir name, so the newest sorts first.
func fakeKey(i int) string {
	return fmt.Sprintf("%d.M1P1Q%d.fake", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()+int64(i), i)
}

// ListArchiveIndex implements Client for tests.
func (f *Fake) ListArchiveIndex(_ context.Context, req *agentv1.ListArchiveIndexRequest, _ ...grpc.CallOption) (*agentv1.ListArchiveIndexResponse, error) {
	f.archives.mu.Lock()
	defer f.archives.mu.Unlock()
	if req.GetLimit() < 1 || req.GetLimit() > archiveMaxPage || req.GetOffset() < 0 {
		return nil, status.Error(codes.InvalidArgument, "a limit of 1 to 100 and an offset from 0")
	}
	msgs := f.archives.lists[req.GetList()]
	out := &agentv1.ListArchiveIndexResponse{Total: int32(len(msgs))} //nolint:gosec // G115: a test's few messages
	for i := len(msgs) - 1 - int(req.GetOffset()); i >= 0 && len(out.Entries) < int(req.GetLimit()); i-- {
		if m, err := mail.ReadMessage(strings.NewReader(msgs[i])); err == nil {
			out.Entries = append(out.Entries, entryOf(fakeKey(i), m.Header))
		}
	}
	return out, nil
}

// ListArchiveMessage implements Client for tests.
func (f *Fake) ListArchiveMessage(_ context.Context, req *agentv1.ListArchiveMessageRequest, _ ...grpc.CallOption) (*agentv1.ListArchiveMessageResponse, error) {
	f.archives.mu.Lock()
	defer f.archives.mu.Unlock()
	for i, raw := range f.archives.lists[req.GetList()] {
		if fakeKey(i) != req.GetKey() {
			continue
		}
		m, err := mail.ReadMessage(strings.NewReader(raw))
		if err != nil {
			return nil, status.Error(codes.DataLoss, "the message cannot be read")
		}
		text, cut, _ := plainText(textproto.MIMEHeader(m.Header), m.Body, 0)
		return &agentv1.ListArchiveMessageResponse{Entry: entryOf(fakeKey(i), m.Header), Text: text, Truncated: cut}, nil
	}
	return nil, status.Error(codes.NotFound, "no such message")
}
