package lists_test

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/siyamex/XCP/internal/lists"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

func ptr(s string) *string { return &s }

func (e *env) policy(fqdn string) string {
	e.mm.mu.Lock()
	defer e.mm.mu.Unlock()
	return e.mm.lists[fqdn]["archive_policy"]
}

func TestArchives(t *testing.T) {
	e := newEnv(t)
	l := e.make(t, "news")
	if l.Archive != lists.ArchiveNever || e.policy("news@alice.example") != "never" {
		t.Fatalf("a new list archives nothing until its owner says so: %q, Mailman %q", l.Archive, e.policy("news@alice.example"))
	}
	e.agent.AddArchiveMessage("news@alice.example", "From: Alice Smith <alice@example.org>\r\nSubject: Hello from bob@example.net\r\nDate: Thu, 01 Jan 2026 10:00:00 +0000\r\n\r\nWrite to carol@example.com for tickets.\r\n")
	e.agent.AddArchiveMessage("news@alice.example", "From: dave@example.org\r\nSubject: Second\r\n\r\nMore.\r\n")

	// the owner reads the archive whatever the setting; the newest first
	page, err := e.svc.Archive(ctx, e.alice, "alice", l.ID, 0, 10)
	if err != nil || page.Total != 2 || page.Items[0].Subject != "Second" || page.Items[1].From != "Alice Smith <alice@example.org>" {
		t.Fatalf("owner's index: %+v %v", page, err)
	}
	msg, err := e.svc.ArchivePost(ctx, e.alice, "alice", l.ID, page.Items[1].Key)
	if err != nil || !strings.Contains(msg.Text, "carol@example.com") {
		t.Fatalf("owner's message: %+v %v", msg, err)
	}
	if _, err := e.svc.Archive(ctx, e.bob, "alice", l.ID, 0, 10); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another customer read the archive: %v", err)
	}

	// not public: the public page knows nothing of it
	if _, err := e.svc.PublicArchive(ctx, client, "news@alice.example", 0, 10); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a list that is not public was shown: %v", err)
	}
	var ve *validate.Error
	if _, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Archive: ptr("everyone")}); !errors.As(err, &ve) || ve.Field != "archive" {
		t.Fatalf("a bad setting: %v", err)
	}
	l2, err := e.svc.Update(ctx, client, e.alice, "alice", l.ID, lists.Patch{Archive: ptr("public")})
	if err != nil || l2.Archive != lists.ArchivePublic || e.policy("news@alice.example") != "public" || e.audits(t, "list.update") != 1 {
		t.Fatalf("made public: %+v %v, Mailman %q", l2, err, e.policy("news@alice.example"))
	}

	// public: addresses are masked in the sender, the subject and the text
	pub, err := e.svc.PublicArchive(ctx, client, "News@Alice.example", 0, 10)
	if err != nil || pub.Total != 2 || pub.Items[1].From != "Alice Smith" || pub.Items[0].From != "d…@example.org" || pub.Items[1].Subject != "Hello from b…@example.net" {
		t.Fatalf("public index: %+v %v", pub, err)
	}
	pm, err := e.svc.PublicArchivePost(ctx, client, "news@alice.example", pub.Items[1].Key)
	if err != nil || strings.Contains(pm.Text, "carol@") || !strings.Contains(pm.Text, "c…@example.com") {
		t.Fatalf("public message: %+v %v", pm, err)
	}
	if _, err := e.svc.PublicArchivePost(ctx, client, "news@alice.example", "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a missing message: %v", err)
	}

	// a suspended account's archive is not public
	if err := e.db.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE accounts SET status = 'suspended' WHERE id = 'alice'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PublicArchive(ctx, client, "news@alice.example", 0, 10); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a suspended account's archive was shown: %v", err)
	}
}

// Lists made before archives existed have Mailman's default (public); the panel turns that to its own record, never, when it starts.
func TestReconcileArchives(t *testing.T) {
	e := newEnv(t)
	e.make(t, "old")
	e.mm.mu.Lock()
	e.mm.lists["old@alice.example"]["archive_policy"] = "public"
	e.mm.mu.Unlock()
	e.svc.ReconcileArchives(ctx)
	if p := e.policy("old@alice.example"); p != "never" {
		t.Fatalf("Mailman still archives %q", p)
	}
}
