package lists

import (
	"context"
	"database/sql"
	"errors"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Archives (ADR-0158): Mailman's prototype archiver keeps a list's posts; the agent reads them. A list's archive is never (the default),
// private (its owner reads it here) or public (anyone reads it, addresses masked). The panel's record is the truth: Mailman's archive_policy
// is set from it when a list is made, viewed or changed, and for every list when the panel starts.

// Archive settings.
const (
	ArchiveNever   = "never"
	ArchivePrivate = "private"
	ArchivePublic  = "public"
)

var archiveSettings = []string{ArchiveNever, ArchivePrivate, ArchivePublic}

// ArchiveEntry is one post in an archive's index.
type ArchiveEntry struct {
	Key     string    `json:"key"`
	Date    time.Time `json:"date"`
	From    string    `json:"from"`
	Subject string    `json:"subject"`
}

// ArchivePage is a page of an archive, newest first.
type ArchivePage struct {
	List  string         `json:"list"`
	Items []ArchiveEntry `json:"items"`
	Total int            `json:"total"`
}

// ArchiveMessage is one post.
type ArchiveMessage struct {
	ArchiveEntry
	List      string `json:"list"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

// syncArchive sets Mailman's archive_policy to the panel's setting when it differs (best effort: the next view tries again).
func (s *Service) syncArchive(ctx context.Context, mm *Mailman, l *store.MailingList, c *Config) {
	if c.ArchivePolicy != l.Archive {
		_ = mm.PatchConfig(ctx, fqdn(l), url.Values{"archive_policy": {l.Archive}})
	}
}

// ReconcileArchives sets every list's archive_policy in Mailman from the panel's record; run once when the panel starts, so lists made before
// archives existed (Mailman's default is public) archive nothing until their owner says so. Mailman being away is not an error.
func (s *Service) ReconcileArchives(ctx context.Context) {
	ls, err := s.db.AllMailingLists(ctx)
	if err != nil {
		return
	}
	for i := range ls {
		lctx, mm := s.on(ctx, ls[i].AccountID)
		if c, err := mm.GetConfig(lctx, fqdn(&ls[i])); err == nil {
			s.syncArchive(lctx, mm, &ls[i], c)
		}
	}
}

func (s *Service) setArchive(ctx context.Context, l *store.MailingList, archive string) error {
	if !slices.Contains(archiveSettings, archive) {
		return bad("archive", "never, private or public")
	}
	actx, mm := s.on(ctx, l.AccountID)
	if err := mm.PatchConfig(actx, fqdn(l), url.Values{"archive_policy": {archive}}); err != nil {
		return s.mailmanErr(err)
	}
	l.Archive = archive
	return s.db.Tx(ctx, func(tx *sql.Tx) error { return store.SetMailingListArchive(ctx, tx, l.ID, archive) })
}

func archiveErr(err error) error {
	switch status.Code(err) {
	case codes.NotFound:
		if strings.Contains(status.Convert(err).Message(), "Mailman") {
			return apperr.NewConflict("lists_unavailable", "mailing lists are not available on this server")
		}
		return store.ErrNotFound
	case codes.InvalidArgument:
		return bad("key", "a message of the archive")
	}
	return err
}

func clampPage(offset, limit int) (int, int) {
	if limit < 1 || limit > 100 {
		limit = 50
	}
	return max(offset, 0), limit
}

func (s *Service) index(ctx context.Context, l *store.MailingList, offset, limit int, mask bool) (*ArchivePage, error) {
	ctx, _ = s.on(ctx, l.AccountID) // the archive is on the list's server
	offset, limit = clampPage(offset, limit)
	res, err := s.agent.ListArchiveIndex(ctx, &agentv1.ListArchiveIndexRequest{List: fqdn(l), Offset: int32(offset), Limit: int32(limit)}) //nolint:gosec // G115: clamped above
	if err != nil {
		return nil, archiveErr(err)
	}
	out := &ArchivePage{List: fqdn(l), Items: []ArchiveEntry{}, Total: int(res.GetTotal())}
	for _, e := range res.GetEntries() {
		out.Items = append(out.Items, entry(e, mask))
	}
	return out, nil
}

func (s *Service) message(ctx context.Context, l *store.MailingList, key string, mask bool) (*ArchiveMessage, error) {
	ctx, _ = s.on(ctx, l.AccountID)
	res, err := s.agent.ListArchiveMessage(ctx, &agentv1.ListArchiveMessageRequest{List: fqdn(l), Key: key})
	if err != nil {
		return nil, archiveErr(err)
	}
	m := &ArchiveMessage{ArchiveEntry: entry(res.GetEntry(), mask), List: fqdn(l), Text: res.GetText(), Truncated: res.GetTruncated()}
	if mask {
		m.Text = maskAddresses(m.Text)
	}
	return m, nil
}

func entry(e *agentv1.ListArchiveEntry, mask bool) ArchiveEntry {
	out := ArchiveEntry{Key: e.GetKey(), Date: time.Unix(e.GetDateUnix(), 0).UTC(), From: e.GetFrom(), Subject: e.GetSubject()}
	if mask {
		out.From = maskFrom(out.From)
		out.Subject = maskAddresses(out.Subject)
	}
	return out
}

var addressRe = regexp.MustCompile(`([A-Za-z0-9])[A-Za-z0-9._%+-]*@([A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+)`)

// maskAddresses hides the mailbox part of every address in public text ("a…@example.com"), so a public archive is no list of addresses.
func maskAddresses(s string) string { return addressRe.ReplaceAllString(s, "$1…@$2") }

// maskFrom shows a sender's name, or the masked address when there is no name.
func maskFrom(from string) string {
	if a, err := mail.ParseAddress(from); err == nil {
		if a.Name != "" {
			return maskAddresses(a.Name)
		}
		return maskAddresses(a.Address)
	}
	return maskAddresses(from)
}

// Archive is a page of a list's archive for the list's account (whatever the setting: posts kept before it was turned off stay readable here).
func (s *Service) Archive(ctx context.Context, p *auth.Principal, accountID, id string, offset, limit int) (*ArchivePage, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	return s.index(ctx, l, offset, limit, false)
}

// ArchivePost is one post of a list's archive for the list's account.
func (s *Service) ArchivePost(ctx context.Context, p *auth.Principal, accountID, id, key string) (*ArchiveMessage, error) {
	a, err := s.access(ctx, p, accountID)
	if err != nil {
		return nil, err
	}
	l, err := s.own(ctx, a, id)
	if err != nil {
		return nil, err
	}
	return s.message(ctx, l, key, false)
}

// publicList is a list whose archive anyone may read: public, of an active account. Anything else is not found, so the page says nothing
// about lists that are not public.
func (s *Service) publicList(ctx context.Context, address string) (*store.MailingList, error) {
	name, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	if !ok || !nameRe.MatchString(name) || domain == "" {
		return nil, store.ErrNotFound
	}
	l, err := s.db.MailingListByAddress(ctx, name, domain)
	if err != nil {
		return nil, err
	}
	if l.Archive != ArchivePublic {
		return nil, store.ErrNotFound
	}
	a, err := s.db.AccountByID(ctx, l.AccountID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && a.Status != store.AccountActive) {
		return nil, store.ErrNotFound
	}
	return l, err
}

// PublicArchive is a page of a public archive, addresses masked.
func (s *Service) PublicArchive(ctx context.Context, c auth.Client, address string, offset, limit int) (*ArchivePage, error) {
	if err := s.limitPublic(c); err != nil {
		return nil, err
	}
	l, err := s.publicList(ctx, address)
	if err != nil {
		return nil, err
	}
	return s.index(ctx, l, offset, limit, true)
}

// PublicArchivePost is one post of a public archive, addresses masked.
func (s *Service) PublicArchivePost(ctx context.Context, c auth.Client, address, key string) (*ArchiveMessage, error) {
	if err := s.limitPublic(c); err != nil {
		return nil, err
	}
	l, err := s.publicList(ctx, address)
	if err != nil {
		return nil, err
	}
	return s.message(ctx, l, key, true)
}

// limitPublic allows 120 public archive reads per client address in ten minutes: enough to read, too few to copy a large archive quickly.
func (s *Service) limitPublic(c auth.Client) error {
	if ok, wait := s.pub.Allowed(c.IP); !ok {
		return &auth.RateLimitedError{RetryAfter: wait}
	}
	s.pub.Fail(c.IP)
	return nil
}
