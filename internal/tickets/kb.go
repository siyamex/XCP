package tickets

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// ---- the knowledgebase (ADR-0226) ----

// Knowledgebase bounds.
const (
	MaxArticles    = 500
	MaxArticleBody = 20000
)

// Article is a help article. Body is left out of lists.
type Article struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Title     string `json:"title"`
	Excerpt   string `json:"excerpt"`
	Body      string `json:"body,omitempty"`
	Published bool   `json:"published"`
	Public    bool   `json:"public"`
	Position  int    `json:"position"`
	Views     int    `json:"views"`
	Mine      bool   `json:"mine"` // the reader's side wrote it, so may change it
}

// ArticleInput writes an article.
type ArticleInput struct {
	Category  string `json:"category"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Published bool   `json:"published"`
	Public    bool   `json:"public"`
	Position  int    `json:"position"`
}

const articleCols = `id, owner_id, category, title, substr(body, 1, 200), published, public, position, views`

// readers are the sides whose articles p reads: their own side's, a customer's handler's, a reseller's the admins' too.
func (s *Service) readers(ctx context.Context, p *auth.Principal) (owners []string, own string, err error) {
	if own, ok := deskOwner(p); ok {
		if p.Login.Role == store.RoleReseller {
			return []string{own, ""}, own, nil
		}
		return []string{own}, own, nil
	}
	h, err := s.handlerFor(ctx, p)
	if err != nil {
		return nil, "", err
	}
	return []string{h}, "\x00", nil // a customer writes none
}

func scanArticles(rows *sql.Rows, own string) ([]Article, error) {
	defer rows.Close()
	out := []Article{}
	for rows.Next() {
		var a Article
		var owner string
		if err := rows.Scan(&a.ID, &owner, &a.Category, &a.Title, &a.Excerpt, &a.Published, &a.Public, &a.Position, &a.Views); err != nil {
			return nil, err
		}
		a.Mine = owner == own
		out = append(out, a)
	}
	return out, rows.Err()
}

func like(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.TrimSpace(q)) + "%"
}

// Articles lists what p may read, matching q in the title or text when given; drafts only to the side that wrote them.
func (s *Service) Articles(ctx context.Context, p *auth.Principal, q string) ([]Article, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	owners, own, err := s.readers(ctx, p)
	if err != nil {
		return nil, err
	}
	other := owners[len(owners)-1] // readers gives one side or two
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+articleCols+` FROM kb_articles WHERE (owner_id = ? OR owner_id = ?)
		AND (published = 1 OR owner_id = ?) AND (title LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\')
		ORDER BY owner_id <> '' DESC, category, position, title LIMIT 200`, owners[0], other, own, like(q), like(q))
	if err != nil {
		return nil, err
	}
	return scanArticles(rows, own)
}

// Article returns one article p may read, counting the view.
func (s *Service) Article(ctx context.Context, p *auth.Principal, id string) (Article, error) {
	if p == nil {
		return Article{}, apperr.ErrForbidden
	}
	owners, own, err := s.readers(ctx, p)
	if err != nil {
		return Article{}, err
	}
	a, owner, err := s.article(ctx, id)
	if err != nil {
		return Article{}, err
	}
	if !slices.Contains(owners, owner) || (!a.Published && owner != own) {
		return Article{}, store.ErrNotFound
	}
	a.Mine = owner == own
	return a, s.viewed(ctx, id)
}

// PublicArticles are the admins' published articles marked public, for the store page.
func (s *Service) PublicArticles(ctx context.Context, q string) ([]Article, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+articleCols+` FROM kb_articles WHERE owner_id = '' AND published = 1 AND public = 1
		AND (title LIKE ? ESCAPE '\' OR body LIKE ? ESCAPE '\') ORDER BY category, position, title LIMIT 200`, like(q), like(q))
	if err != nil {
		return nil, err
	}
	return scanArticles(rows, "\x00")
}

// PublicArticle is one of them.
func (s *Service) PublicArticle(ctx context.Context, id string) (Article, error) {
	a, owner, err := s.article(ctx, id)
	if err != nil {
		return Article{}, err
	}
	if owner != "" || !a.Published || !a.Public {
		return Article{}, store.ErrNotFound
	}
	return a, s.viewed(ctx, id)
}

func (s *Service) article(ctx context.Context, id string) (Article, string, error) {
	var a Article
	var owner string
	err := s.db.R.QueryRowContext(ctx, `SELECT id, owner_id, category, title, body, published, public, position, views FROM kb_articles WHERE id = ?`, id).
		Scan(&a.ID, &owner, &a.Category, &a.Title, &a.Body, &a.Published, &a.Public, &a.Position, &a.Views)
	if errors.Is(err, sql.ErrNoRows) {
		return a, "", store.ErrNotFound
	}
	a.Excerpt = excerpt(a.Body)
	return a, owner, err
}

func (s *Service) viewed(ctx context.Context, id string) error {
	_, err := s.db.W.ExecContext(ctx, `UPDATE kb_articles SET views = views + 1 WHERE id = ?`, id)
	return err
}

func cleanArticle(in ArticleInput, owner string) (ArticleInput, error) {
	in.Category, in.Title, in.Body = strings.TrimSpace(in.Category), strings.TrimSpace(in.Title), strings.TrimSpace(strings.ReplaceAll(in.Body, "\r\n", "\n"))
	switch {
	case in.Title == "" || utf8.RuneCountInString(in.Title) > 200:
		return in, bad("title", "1 to 200 characters")
	case utf8.RuneCountInString(in.Category) > 60:
		return in, bad("category", "at most 60 characters")
	case in.Body == "" || len(in.Body) > MaxArticleBody:
		return in, bad("body", "1 to 20000 characters")
	case in.Position < 0 || in.Position > 10000:
		return in, bad("position", "0 to 10000")
	case in.Public && owner != "":
		return in, bad("public", "only the admins' articles are shown on the store page")
	}
	return in, nil
}

// SaveArticle writes an article of the caller's side; id "" makes a new one.
func (s *Service) SaveArticle(ctx context.Context, c auth.Client, p *auth.Principal, id string, in ArticleInput) (Article, error) {
	owner, ok := deskOwner(p)
	if !ok {
		return Article{}, apperr.ErrForbidden
	}
	in, err := cleanArticle(in, owner)
	if err != nil {
		return Article{}, err
	}
	now := store.FormatTime(time.Now())
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if id == "" {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM kb_articles WHERE owner_id = ?`, owner).Scan(&n); err != nil {
				return err
			}
			if n >= MaxArticles {
				return apperr.NewConflict("limit_reached", "at most 500 articles")
			}
			id = ids.New()
			_, err := tx.ExecContext(ctx, `INSERT INTO kb_articles (id, owner_id, category, title, body, published, public, position, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, owner, in.Category, in.Title, in.Body, in.Published, in.Public, in.Position, now, now)
			if err != nil {
				return err
			}
		} else {
			r, err := tx.ExecContext(ctx, `UPDATE kb_articles SET category = ?, title = ?, body = ?, published = ?, public = ?, position = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
				in.Category, in.Title, in.Body, in.Published, in.Public, in.Position, now, id, owner)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return store.ErrNotFound
			}
		}
		return s.audit.RecordTx(ctx, tx, kbEvent(c, p, "kb.save", id, in.Title))
	})
	if err != nil {
		return Article{}, err
	}
	a, _, err := s.article(ctx, id)
	a.Mine = true
	return a, err
}

// DeleteArticle removes an article of the caller's side.
func (s *Service) DeleteArticle(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	owner, ok := deskOwner(p)
	if !ok {
		return apperr.ErrForbidden
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `DELETE FROM kb_articles WHERE id = ? AND owner_id = ?`, id, owner)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return store.ErrNotFound
		}
		return s.audit.RecordTx(ctx, tx, kbEvent(c, p, "kb.delete", id, ""))
	})
}

func excerpt(body string) string {
	if utf8.RuneCountInString(body) <= 200 {
		return body
	}
	return string([]rune(body)[:200])
}

func kbEvent(c auth.Client, p *auth.Principal, action, id, title string) audit.Event {
	e := event(c, p, action, id, map[string]any{"title": title})
	e.TargetType = "kb_article"
	return e
}
