package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Ticket states.
const (
	TicketOpen       = "open"     // waits for the handler
	TicketAnswered   = "answered" // waits for the opener
	TicketClosed     = "closed"
	TicketOnHold     = "on_hold"     // the handler set it aside (ADR-0213)
	TicketInProgress = "in_progress" // the handler is on it
)

// Ticket is a conversation. HandlerID is the reseller who answers it, or "" for the admin.
type Ticket struct {
	ID         string
	Subject    string
	Status     string
	OpenerID   string
	OpenerRole string
	OpenerName string
	AccountID  string
	HandlerID  string
	Escalated  bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ClosedAt   *time.Time
	// ADR-0213.
	DepartmentID string
	Priority     string
	AssigneeID   string
	// ADR-0250.
	MergedInto string
	Rating     int // 1 to 5; 0: not rated
	RatingNote string
}

// TicketMessage is one message of a ticket. A note is for the handling side only.
type TicketMessage struct {
	ID         string
	TicketID   string
	AuthorID   string
	AuthorRole string
	AuthorName string
	Body       string
	Note       bool
	Via        string // panel or email
	CreatedAt  time.Time
}

const ticketColumns = `id, subject, status, opener_id, opener_role, opener_name, COALESCE(account_id, ''), handler_id, escalated, created_at, updated_at, closed_at, department_id, priority, assignee_id, merged_into, rating, rating_note`

func scanTicket(s scanner) (*Ticket, error) {
	var t Ticket
	var esc int
	var created, updated string
	var closed sql.NullString
	err := s.Scan(&t.ID, &t.Subject, &t.Status, &t.OpenerID, &t.OpenerRole, &t.OpenerName, &t.AccountID, &t.HandlerID, &esc, &created, &updated, &closed, &t.DepartmentID, &t.Priority, &t.AssigneeID, &t.MergedInto, &t.Rating, &t.RatingNote)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	t.Escalated = esc != 0
	var errs [3]error
	t.CreatedAt, errs[0] = ParseTime(created)
	t.UpdatedAt, errs[1] = ParseTime(updated)
	t.ClosedAt, errs[2] = NullTime(closed)
	return &t, errors.Join(errs[:]...)
}

// TicketByID returns one ticket.
func (db *DB) TicketByID(ctx context.Context, id string) (*Ticket, error) {
	return scanTicket(db.R.QueryRowContext(ctx, `SELECT `+ticketColumns+` FROM tickets WHERE id = ?`, id))
}

// TicketFilter selects tickets. Handler "*" is every handler; Opener and Account are empty for any.
type TicketFilter struct {
	HandlerID string // "*" for any; "" for the admin's
	OpenerID  string
	AccountID string
	Status    string
	Limit     int
	// ADR-0213: a department, a priority, an assignee, and words in the subject, the opener's name or a message.
	DepartmentID string
	Priority     string
	AssigneeID   string
	Query        string
}

// ListTickets returns tickets, the most recently active first.
func (db *DB) ListTickets(ctx context.Context, f TicketFilter) ([]Ticket, error) {
	q := `SELECT ` + ticketColumns + ` FROM tickets WHERE 1 = 1`
	var args []any
	if f.HandlerID != "*" {
		q += ` AND handler_id = ?`
		args = append(args, f.HandlerID)
	}
	if f.OpenerID != "" {
		q += ` AND opener_id = ?`
		args = append(args, f.OpenerID)
	}
	if f.AccountID != "" {
		q += ` AND account_id = ?`
		args = append(args, f.AccountID)
	}
	if f.Status != "" {
		q += ` AND status = ?`
		args = append(args, f.Status)
	}
	for _, c := range []struct{ col, v string }{{"department_id", f.DepartmentID}, {"priority", f.Priority}, {"assignee_id", f.AssigneeID}} {
		if c.v != "" {
			q += ` AND ` + c.col + ` = ?` //nolint:gosec // G202: fixed column names
			args = append(args, c.v)
		}
	}
	if f.Query != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(f.Query) + "%"
		q += ` AND (id = ? OR subject LIKE ? ESCAPE '\' OR opener_name LIKE ? ESCAPE '\' OR id IN (SELECT ticket_id FROM ticket_messages WHERE body LIKE ? ESCAPE '\'))`
		args = append(args, f.Query, like, like, like)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 200
	}
	q += ` ORDER BY updated_at DESC, rowid DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := db.R.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Ticket{}
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// InsertTicket stores a ticket.
func InsertTicket(ctx context.Context, q querier, t *Ticket) error {
	t.CreatedAt = time.Now().UTC()
	t.UpdatedAt = t.CreatedAt
	t.Status = TicketOpen
	if t.Priority == "" {
		t.Priority = "normal"
	}
	var acct any
	if t.AccountID != "" {
		acct = t.AccountID
	}
	_, err := q.ExecContext(ctx, `INSERT INTO tickets (id, subject, status, opener_id, opener_role, opener_name, account_id, handler_id, escalated, created_at, updated_at, department_id, priority)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
		t.ID, t.Subject, t.Status, t.OpenerID, t.OpenerRole, t.OpenerName, acct, t.HandlerID, FormatTime(t.CreatedAt), FormatTime(t.UpdatedAt), t.DepartmentID, t.Priority)
	return err
}

// InsertTicketMessage stores a message and moves the ticket to status.
func InsertTicketMessage(ctx context.Context, q querier, m *TicketMessage, status string) error {
	m.CreatedAt = time.Now().UTC()
	if m.Via == "" {
		m.Via = "panel"
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO ticket_messages (id, ticket_id, author_id, author_role, author_name, body, note, created_at, via) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.TicketID, m.AuthorID, m.AuthorRole, m.AuthorName, m.Body, b2i(m.Note), FormatTime(m.CreatedAt), m.Via); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `UPDATE tickets SET status = ?, updated_at = ?, closed_at = CASE WHEN ? = 'closed' THEN closed_at ELSE NULL END WHERE id = ?`,
		status, FormatTime(m.CreatedAt), status, m.TicketID)
	return err
}

// SetTicketStatus changes the state of a ticket (closing it, or opening it again).
func SetTicketStatus(ctx context.Context, q querier, id, status string) error {
	now := FormatTime(time.Now())
	_, err := q.ExecContext(ctx, `UPDATE tickets SET status = ?, updated_at = ?, closed_at = CASE WHEN ? = 'closed' THEN ? ELSE NULL END WHERE id = ?`, status, now, status, now, id)
	return err
}

// EscalateTicket hands a ticket to the admin.
func EscalateTicket(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `UPDATE tickets SET handler_id = '', escalated = 1, status = 'open', closed_at = NULL, updated_at = ? WHERE id = ?`, FormatTime(time.Now()), id)
	return err
}

// TicketMessages returns the messages of a ticket, oldest first.
func (db *DB) TicketMessages(ctx context.Context, ticketID string) ([]TicketMessage, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT id, ticket_id, author_id, author_role, author_name, body, note, created_at, via FROM ticket_messages WHERE ticket_id = ? ORDER BY created_at, rowid`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TicketMessage{}
	for rows.Next() {
		var m TicketMessage
		var note int
		var created string
		if err := rows.Scan(&m.ID, &m.TicketID, &m.AuthorID, &m.AuthorRole, &m.AuthorName, &m.Body, &note, &created, &m.Via); err != nil {
			return nil, err
		}
		m.Note = note != 0
		if m.CreatedAt, err = ParseTime(created); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CountTicketMessages counts the messages of a ticket.
func (db *DB) CountTicketMessages(ctx context.Context, ticketID string) (int, error) {
	var n int
	err := db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM ticket_messages WHERE ticket_id = ?`, ticketID).Scan(&n)
	return n, err
}

// CountOpenTickets counts the tickets an opener has not closed.
func CountOpenTickets(ctx context.Context, q querier, openerID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE opener_id = ? AND status != 'closed'`, openerID).Scan(&n)
	return n, err
}

// TicketCountsByStatus counts a handler's tickets by status.
func (db *DB) TicketCountsByStatus(ctx context.Context, handlerID string) (map[string]int, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT status, COUNT(*) FROM tickets WHERE handler_id = ? GROUP BY status`, handlerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}
