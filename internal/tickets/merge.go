package tickets

import (
	"context"
	"database/sql"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/store"
)

// Merging tickets and rating the help (ADR-0250).

// Merge moves a ticket's messages and files into another ticket of the same customer or reseller and closes it. Only the side that
// answers both may; replies by email to the old one go to the other from then on.
func (s *Service) Merge(ctx context.Context, c auth.Client, p *auth.Principal, id, into string) (*Thread, error) {
	from, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if sd != sideHandler {
		return nil, apperr.ErrForbidden
	}
	to, sd2, err := s.load(ctx, p, into)
	if err != nil {
		return nil, bad("into", "no such ticket")
	}
	switch {
	case sd2 != sideHandler:
		return nil, apperr.ErrForbidden
	case from.ID == to.ID:
		return nil, bad("into", "choose another ticket")
	case from.MergedInto != "" || to.MergedInto != "":
		return nil, apperr.NewConflict("merged", "one of the tickets was merged already")
	case from.AccountID != to.AccountID || from.AccountID == "" && from.OpenerID != to.OpenerID: // else one customer would read another's messages
		return nil, bad("into", "both tickets must be of the same customer")
	case from.HandlerID != to.HandlerID:
		return nil, bad("into", "both tickets must be answered by the same side")
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM ticket_messages WHERE ticket_id IN (?, ?)`, from.ID, to.ID).Scan(&n); err != nil {
			return err
		}
		if n > MaxMessages {
			return apperr.NewConflict("limit_reached", "together the tickets are too long")
		}
		for _, q := range []string{`UPDATE ticket_messages SET ticket_id = ? WHERE ticket_id = ?`, `UPDATE ticket_attachments SET ticket_id = ? WHERE ticket_id = ?`, `UPDATE tickets SET merged_into = ? WHERE id = ?`} {
			if _, err := tx.ExecContext(ctx, q, to.ID, from.ID); err != nil {
				return err
			}
		}
		// Tickets merged into this one before follow it.
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET merged_into = ? WHERE merged_into = ?`, to.ID, from.ID); err != nil {
			return err
		}
		if err := store.SetTicketStatus(ctx, tx, from.ID, store.TicketClosed); err != nil {
			return err
		}
		status := to.Status
		if from.Status == store.TicketOpen { // what waited for an answer still does
			status = store.TicketOpen
		}
		if err := store.SetTicketStatus(ctx, tx, to.ID, status); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.merge", from.ID, map[string]any{"into": to.ID}))
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, p, to.ID)
}

// Rate stores what the opener thinks of the help, 1 (bad) to 5 (very good). It can be changed.
func (s *Service) Rate(ctx context.Context, c auth.Client, p *auth.Principal, id string, rating int, note string) (*Thread, error) {
	t, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if sd != sideOpener {
		return nil, apperr.ErrForbidden
	}
	if t.MergedInto != "" || t.Status != store.TicketAnswered && t.Status != store.TicketClosed {
		return nil, apperr.NewConflict("not_answered", "a ticket can be rated once it was answered")
	}
	if rating < 1 || rating > 5 {
		return nil, bad("rating", "1 to 5")
	}
	if note != "" {
		if note, err = cleanBody("note", note, 500); err != nil {
			return nil, err
		}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET rating = ?, rating_note = ? WHERE id = ?`, rating, note, t.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.rate", t.ID, map[string]any{"rating": rating}))
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, p, id)
}
