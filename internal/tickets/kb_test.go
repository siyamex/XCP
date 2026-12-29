package tickets_test

import (
	"errors"
	"testing"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/tickets"
)

func TestKnowledgebase(t *testing.T) {
	e := newEnv(t)
	body := "Open Email, then Mailboxes.\n\nChoose New mailbox."
	mail, err := e.svc.SaveArticle(ctx, client, e.admin, "", tickets.ArticleInput{Category: "Email", Title: "Make a mailbox", Body: body, Published: true, Public: true})
	if err != nil || !mail.Mine || mail.Body != body {
		t.Fatalf("%+v %v", mail, err)
	}
	draft, err := e.svc.SaveArticle(ctx, client, e.admin, "", tickets.ArticleInput{Title: "Draft", Body: "not yet"})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := e.svc.SaveArticle(ctx, client, e.r1, "", tickets.ArticleInput{Title: "R1 help on mailboxes", Body: "ask r1", Published: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []tickets.ArticleInput{{Title: "", Body: "x"}, {Title: "x"}, {Title: "x", Body: "y", Position: -1}} {
		if _, err := e.svc.SaveArticle(ctx, client, e.admin, "", bad); err == nil {
			t.Errorf("saved %+v", bad)
		}
	}
	if _, err := e.svc.SaveArticle(ctx, client, e.r1, "", tickets.ArticleInput{Title: "x", Body: "y", Public: true}); err == nil {
		t.Error("a reseller's article made public")
	}
	if _, err := e.svc.SaveArticle(ctx, client, e.bob, "", tickets.ArticleInput{Title: "x", Body: "y"}); !errors.Is(err, apperr.ErrForbidden) {
		t.Errorf("a customer wrote one: %v", err)
	}
	if _, err := e.svc.SaveArticle(ctx, client, e.r1, mail.ID, tickets.ArticleInput{Title: "mine now", Body: "y"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a reseller changed the admins' article: %v", err)
	}

	titles := func(l []tickets.Article) (out []string) {
		for _, a := range l {
			out = append(out, a.Title)
		}
		return out
	}
	// bob (the admins' customer) reads the admins' published ones; alice (r1's) r1's; r1 both; the admin its draft too.
	if l, _ := e.svc.Articles(ctx, e.bob, ""); len(l) != 1 || l[0].Title != "Make a mailbox" || l[0].Mine || l[0].Body != "" {
		t.Errorf("bob: %+v", l)
	}
	if l, _ := e.svc.Articles(ctx, e.alice, ""); len(l) != 1 || l[0].ID != r1.ID {
		t.Errorf("alice: %v", titles(l))
	}
	if l, _ := e.svc.Articles(ctx, e.r1, "mailbox"); len(l) != 2 {
		t.Errorf("r1 searching: %v", titles(l))
	}
	if l, _ := e.svc.Articles(ctx, e.admin, ""); len(l) != 2 {
		t.Errorf("admin: %v", titles(l))
	}
	if l, _ := e.svc.Articles(ctx, e.bob, "100%"); len(l) != 0 {
		t.Errorf("a %% matched everything: %v", titles(l))
	}
	if _, err := e.svc.Article(ctx, e.bob, draft.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("bob read a draft: %v", err)
	}
	if _, err := e.svc.Article(ctx, e.carol, r1.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("carol read r1's: %v", err)
	}
	if a, err := e.svc.Article(ctx, e.bob, mail.ID); err != nil || a.Body != body {
		t.Errorf("bob reading: %+v %v", a, err)
	}

	// The store page: the admins' public, published ones, to anyone.
	if l, _ := e.svc.PublicArticles(ctx, ""); len(l) != 1 || l[0].ID != mail.ID {
		t.Errorf("public: %v", titles(l))
	}
	if _, err := e.svc.PublicArticle(ctx, r1.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("r1's article public: %v", err)
	}
	if a, _ := e.svc.PublicArticle(ctx, mail.ID); a.Views != 1 { // read before this view: bob's
		t.Errorf("views: %d", a.Views)
	}

	if err := e.svc.DeleteArticle(ctx, client, e.r1, mail.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("r1 removed the admins' article: %v", err)
	}
	if err := e.svc.DeleteArticle(ctx, client, e.admin, mail.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := e.svc.PublicArticles(ctx, ""); len(l) != 0 {
		t.Errorf("after removal: %v", titles(l))
	}
}
