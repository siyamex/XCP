// Package tickets is the support inbox between the panel's users (ADM-SUP-01, RSL-SUP-01, USR-SUP-01,
// ADR-0106): a customer writes to its reseller (or to the admin when it has none), a reseller
// escalates a customer's ticket to the admin or writes to the admin itself, and each side answers in
// the panel. The handling side may leave notes the other side never sees.
package tickets

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bounds.
const (
	MinSubject      = 3
	MaxSubject      = 150
	MaxBody         = 8000
	MaxOpenPerLogin = 10
	MaxMessages     = 200
)

// Event says that a message was written, for whoever tells the other side.
type Event struct {
	Ticket   store.Ticket
	Message  store.TicketMessage
	ToHandle bool // written by the opener (the handling side should hear); else by the handling side
	New      bool // it opens the ticket
}

// Service keeps the tickets.
type Service struct {
	db    *store.DB
	audit *audit.Recorder
	// OnMessage is called after a message that the other side should hear about (not for notes).
	OnMessage func(ctx context.Context, e Event)
	// OnAssign is called when a ticket is given to someone (ADR-0213).
	OnAssign func(ctx context.Context, t store.Ticket, assigneeID string)
}

// NewService returns the service.
func NewService(db *store.DB, rec *audit.Recorder) *Service {
	return &Service{db: db, audit: rec}
}

// Ticket is a ticket as its reader sees it.
type Ticket struct {
	ID         string `json:"id"`
	Subject    string `json:"subject"`
	Status     string `json:"status"` // open: waits for the handler; answered: waits for the opener; closed
	OpenerName string `json:"opener_name"`
	OpenerRole string `json:"opener_role"` // user or reseller
	Handler    string `json:"handler"`     // reseller, admin
	Escalated  bool   `json:"escalated"`
	Priority   string `json:"priority"`
	Department string `json:"department"` // its name; "" for none
	// DepartmentID and AssigneeID are shown to the answering side only.
	DepartmentID string    `json:"department_id,omitempty"`
	AssigneeID   string    `json:"assignee_id,omitempty"`
	Assignee     string    `json:"assignee,omitempty"`
	Mine         bool      `json:"mine"`    // the reader opened it (else it is in the reader's inbox)
	Waiting      bool      `json:"waiting"` // it waits for the reader
	Messages     int       `json:"messages,omitempty"`
	MergedInto   string    `json:"merged_into,omitempty"` // the ticket that has its messages now (ADR-0250)
	Rating       int       `json:"rating,omitempty"`      // the opener's, 1 to 5
	RatingNote   string    `json:"rating_note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Message is one message of a ticket.
type Message struct {
	ID        string     `json:"id"`
	Author    string     `json:"author"`
	Role      string     `json:"role"` // user, reseller, admin
	Mine      bool       `json:"mine"`
	Note      bool       `json:"note"`
	Via       string     `json:"via"` // panel or email
	Body      string     `json:"body"`
	Files     []FileInfo `json:"files"`
	CreatedAt time.Time  `json:"created_at"`
}

// Thread is a ticket with its messages.
type Thread struct {
	Ticket   Ticket    `json:"ticket"`
	Messages []Message `json:"messages"`
	// CanEscalate: the reader is the reseller handling it and the admin is not yet.
	CanEscalate bool `json:"can_escalate"`
	// CanNote: the reader is on the handling side and may leave notes.
	CanNote bool `json:"can_note"`
}

// List is what a reader has.
type List struct {
	Items []Ticket `json:"items"`
	// Waiting counts the tickets that wait for the reader.
	Waiting int `json:"waiting"`
}

var errMerged = apperr.NewConflict("merged", "this ticket was merged into another: write there")

type side int

const (
	sideNone side = iota
	sideOpener
	sideHandler
)

func event(c auth.Client, p *auth.Principal, action, target string, details map[string]any) audit.Event {
	return audit.Event{
		IP: c.IP, UserAgent: c.UserAgent, RequestID: c.RequestID, Action: action, Result: audit.ResultOK,
		TargetType: "ticket", TargetID: target, Details: details,
		ActorID: p.Login.ID, ImpersonatorID: p.Session.ImpersonatorID, Role: p.Login.Role,
	}
}

func bad(field, msg string) error {
	return &validate.Error{Field: field, Code: validate.CodeFormat, Message: msg}
}

// sideOf says on which side of a ticket the caller stands. The admin is on the handling side of every
// ticket; a reseller of the ones handed to it and as the opener of its own; a customer of its account's.
func sideOf(p *auth.Principal, t *store.Ticket) side {
	if p == nil {
		return sideNone
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return sideHandler
	case store.RoleReseller:
		switch {
		case t.HandlerID == p.Login.ID:
			return sideHandler
		case t.OpenerID == p.Login.ID:
			return sideOpener
		}
	case store.RoleUser:
		if p.Login.AccountID != "" && t.AccountID == p.Login.AccountID {
			return sideOpener
		}
	}
	return sideNone
}

func handlerName(t *store.Ticket) string {
	if t.HandlerID == "" {
		return "admin"
	}
	return "reseller"
}

func (s *Service) view(ctx context.Context, p *auth.Principal, t *store.Ticket) Ticket {
	sd := sideOf(p, t)
	waiting := (sd == sideHandler && t.Status == store.TicketOpen) || (sd == sideOpener && t.Status == store.TicketAnswered)
	v := Ticket{
		ID: t.ID, Subject: t.Subject, Status: t.Status, OpenerName: t.OpenerName, OpenerRole: t.OpenerRole, Handler: handlerName(t), Escalated: t.Escalated,
		Priority: t.Priority, Mine: t.OpenerID == p.Login.ID || (p.Login.Role == store.RoleUser && sd == sideOpener), Waiting: waiting, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
		MergedInto: t.MergedInto, Rating: t.Rating, RatingNote: t.RatingNote,
	}
	if t.DepartmentID != "" {
		_ = s.db.R.QueryRowContext(ctx, `SELECT name FROM ticket_departments WHERE id = ?`, t.DepartmentID).Scan(&v.Department)
	}
	if sd == sideHandler {
		v.DepartmentID, v.AssigneeID = t.DepartmentID, t.AssigneeID
		if t.AssigneeID != "" {
			_ = s.db.R.QueryRowContext(ctx, `SELECT username FROM logins WHERE id = ?`, t.AssigneeID).Scan(&v.Assignee)
		}
	}
	return v
}

func (s *Service) load(ctx context.Context, p *auth.Principal, id string) (*store.Ticket, side, error) {
	if p == nil {
		return nil, sideNone, apperr.ErrForbidden
	}
	t, err := s.db.TicketByID(ctx, id)
	if err != nil {
		return nil, sideNone, err
	}
	sd := sideOf(p, t)
	if sd == sideNone {
		return nil, sideNone, store.ErrNotFound
	}
	return t, sd, nil
}

// ListFilter narrows a list (ADR-0213). Assignee "me" is the caller.
type ListFilter struct {
	Status       string
	All          bool
	DepartmentID string
	Priority     string
	AssigneeID   string
	Query        string
}

// List returns the caller's tickets: an admin's the ones it handles (scope "all": every ticket), a
// reseller's the ones handed to it and the ones it opened, a customer's those of its account.
func (s *Service) List(ctx context.Context, p *auth.Principal, lf ListFilter) (List, error) {
	out := List{Items: []Ticket{}}
	if p == nil {
		return out, apperr.ErrForbidden
	}
	status, all := lf.Status, lf.All
	switch status {
	case "", store.TicketOpen, store.TicketAnswered, store.TicketClosed, store.TicketOnHold, store.TicketInProgress:
	default:
		return out, bad("status", "open, answered, on_hold, in_progress or closed")
	}
	if lf.Priority != "" && !validPriority(lf.Priority) {
		return out, bad("priority", "low, normal, high or urgent")
	}
	if lf.AssigneeID == "me" {
		lf.AssigneeID = p.Login.ID
	}
	if r := []rune(strings.TrimSpace(lf.Query)); len(r) > 100 {
		return out, bad("q", "at most 100 characters")
	}
	base := store.TicketFilter{Status: status, DepartmentID: lf.DepartmentID, Priority: lf.Priority, AssigneeID: lf.AssigneeID, Query: strings.TrimSpace(lf.Query)}
	with := func(f func(*store.TicketFilter)) store.TicketFilter { x := base; f(&x); return x }
	var ts []store.Ticket
	var err error
	switch p.Login.Role {
	case store.RoleAdmin:
		h := ""
		if all {
			h = "*"
		}
		ts, err = s.db.ListTickets(ctx, with(func(f *store.TicketFilter) { f.HandlerID = h }))
	case store.RoleReseller:
		var in, sent []store.Ticket
		if in, err = s.db.ListTickets(ctx, with(func(f *store.TicketFilter) { f.HandlerID = p.Login.ID })); err == nil {
			sent, err = s.db.ListTickets(ctx, with(func(f *store.TicketFilter) { f.HandlerID, f.OpenerID = "*", p.Login.ID }))
		}
		ts = append(in, sent...)
	case store.RoleUser:
		if p.Login.AccountID == "" {
			return out, nil
		}
		ts, err = s.db.ListTickets(ctx, with(func(f *store.TicketFilter) { f.HandlerID, f.AccountID = "*", p.Login.AccountID }))
	default:
		return out, apperr.ErrForbidden
	}
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	for i := range ts {
		if seen[ts[i].ID] {
			continue
		}
		seen[ts[i].ID] = true
		v := s.view(ctx, p, &ts[i])
		if v.Waiting {
			out.Waiting++
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}

// Get returns a ticket with its messages (the notes only for the handling side).
func (s *Service) Get(ctx context.Context, p *auth.Principal, id string) (*Thread, error) {
	t, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	ms, err := s.db.TicketMessages(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	files, err := s.filesOf(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	th := &Thread{
		Ticket: s.view(ctx, p, t), Messages: []Message{}, CanNote: sd == sideHandler,
		CanEscalate: sd == sideHandler && p.Login.Role == store.RoleReseller && t.HandlerID == p.Login.ID && t.OpenerRole == store.RoleUser,
	}
	th.Ticket.Messages = len(ms)
	for _, m := range ms {
		if m.Note && sd != sideHandler {
			continue
		}
		fs := files[m.ID]
		if fs == nil {
			fs = []FileInfo{}
		}
		th.Messages = append(th.Messages, Message{ID: m.ID, Author: m.AuthorName, Role: m.AuthorRole, Mine: m.AuthorID == p.Login.ID, Note: m.Note, Via: m.Via, Body: m.Body, Files: fs, CreatedAt: m.CreatedAt})
	}
	return th, nil
}

// cleanBody trims a message and refuses an empty or too long one, or one with control characters (a newline and a tab are fine).
func cleanBody(field, b string, limit int) (string, error) {
	b = strings.TrimSpace(strings.ReplaceAll(b, "\r\n", "\n"))
	if b == "" {
		return "", bad(field, "write something")
	}
	if utf8.RuneCountInString(b) > limit {
		return "", bad(field, "at most "+strconv.Itoa(limit)+" characters")
	}
	if strings.ContainsFunc(b, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return "", bad(field, "no control characters")
	}
	return b, nil
}

// CreateInput opens a ticket.
type CreateInput struct {
	Subject      string `json:"subject"`
	Body         string `json:"body"`
	DepartmentID string `json:"department_id,omitempty"`
	Priority     string `json:"priority,omitempty"`
	Files        []File `json:"files,omitempty"`
}

// Create opens a ticket: a customer's goes to its reseller (or the admin), a reseller's to the admin.
// The admin does not open tickets.
func (s *Service) Create(ctx context.Context, c auth.Client, p *auth.Principal, in CreateInput) (*Thread, error) {
	return s.create(ctx, c, p, in, "panel")
}

func (s *Service) create(ctx context.Context, c auth.Client, p *auth.Principal, in CreateInput, via string) (*Thread, error) {
	if p == nil {
		return nil, apperr.ErrForbidden
	}
	t := &store.Ticket{ID: ids.New(), OpenerID: p.Login.ID, OpenerRole: p.Login.Role}
	switch p.Login.Role {
	case store.RoleUser:
		if p.Login.AccountID == "" {
			return nil, apperr.ErrForbidden
		}
		a, err := s.db.AccountByID(ctx, p.Login.AccountID)
		if err != nil {
			return nil, err
		}
		t.AccountID, t.HandlerID, t.OpenerName = a.ID, a.OwnerID, a.Username
	case store.RoleReseller:
		t.HandlerID, t.OpenerName = "", p.Login.Username
	default:
		return nil, apperr.ErrForbidden
	}
	subject := strings.Join(strings.Fields(in.Subject), " ")
	if n := utf8.RuneCountInString(subject); n < MinSubject || n > MaxSubject || strings.ContainsFunc(subject, unicode.IsControl) {
		return nil, bad("subject", "3 to 150 characters")
	}
	t.Subject = subject
	body, err := cleanBody("body", in.Body, MaxBody)
	if err != nil {
		return nil, err
	}
	if in.Priority == "" {
		in.Priority = "normal"
	}
	if !validPriority(in.Priority) {
		return nil, bad("priority", "low, normal, high or urgent")
	}
	if err := s.departmentOf(ctx, t.HandlerID, in.DepartmentID); err != nil {
		return nil, err
	}
	t.Priority, t.DepartmentID = in.Priority, in.DepartmentID
	files, err := cleanFiles(in.Files)
	if err != nil {
		return nil, err
	}
	m := &store.TicketMessage{ID: ids.New(), TicketID: t.ID, AuthorID: p.Login.ID, AuthorRole: p.Login.Role, AuthorName: t.OpenerName, Body: body, Via: via}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountOpenTickets(ctx, tx, p.Login.ID)
		if err != nil {
			return err
		}
		if n >= MaxOpenPerLogin {
			return apperr.NewConflict("limit_reached", "close one of your open tickets first")
		}
		if err := store.InsertTicket(ctx, tx, t); err != nil {
			return err
		}
		if err := store.InsertTicketMessage(ctx, tx, m, store.TicketOpen); err != nil {
			return err
		}
		if err := insertFiles(ctx, tx, t.ID, m.ID, files); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.create", t.ID, map[string]any{"subject": t.Subject, "handler": handlerName(t), "via": via}))
	})
	if err != nil {
		return nil, err
	}
	s.announce(ctx, t.ID, m, true, true)
	return s.Get(ctx, p, t.ID)
}

func (s *Service) announce(ctx context.Context, ticketID string, m *store.TicketMessage, toHandler, isNew bool) {
	if s.OnMessage == nil || m.Note {
		return
	}
	t, err := s.db.TicketByID(ctx, ticketID)
	if err != nil {
		return
	}
	s.OnMessage(ctx, Event{Ticket: *t, Message: *m, ToHandle: toHandler, New: isNew})
}

// Reply adds a message. The opener's reopens the ticket; the handling side's marks it answered; a
// note (handling side only) changes nothing for the other side.
func (s *Service) Reply(ctx context.Context, c auth.Client, p *auth.Principal, id, body string, note bool, files []File) (*Thread, error) {
	return s.reply(ctx, c, p, id, body, note, files, "panel")
}

func (s *Service) reply(ctx context.Context, c auth.Client, p *auth.Principal, id, body string, note bool, files []File, via string) (*Thread, error) {
	t, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if t.MergedInto != "" {
		if via == "email" { // an answer to an old mail
			return s.reply(ctx, c, p, t.MergedInto, body, note, files, via)
		}
		return nil, errMerged
	}
	if note && sd != sideHandler {
		return nil, bad("note", "only the side that answers may leave notes")
	}
	text, err := cleanBody("body", body, MaxBody)
	if err != nil {
		return nil, err
	}
	if files, err = cleanFiles(files); err != nil {
		return nil, err
	}
	n, err := s.db.CountTicketMessages(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	if n >= MaxMessages {
		return nil, apperr.NewConflict("limit_reached", "this ticket is long enough: open a new one")
	}
	status := t.Status
	switch {
	case note:
	case sd == sideOpener:
		status = store.TicketOpen
	default:
		status = store.TicketAnswered
	}
	name := p.Login.Username
	if p.Login.Role == store.RoleUser && t.AccountID != "" && p.Login.AccountID == t.AccountID {
		name = t.OpenerName
		if p.Login.Username != "" {
			name = p.Login.Username
		}
	}
	m := &store.TicketMessage{ID: ids.New(), TicketID: t.ID, AuthorID: p.Login.ID, AuthorRole: p.Login.Role, AuthorName: name, Body: text, Note: note, Via: via}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.InsertTicketMessage(ctx, tx, m, status); err != nil {
			return err
		}
		if err := insertFiles(ctx, tx, t.ID, m.ID, files); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.reply", t.ID, map[string]any{"note": note, "via": via}))
	})
	if err != nil {
		return nil, err
	}
	s.announce(ctx, t.ID, m, sd == sideOpener, false)
	return s.Get(ctx, p, t.ID)
}

// Close ends a ticket. Either side may; the opener's next message opens it again.
func (s *Service) Close(ctx context.Context, c auth.Client, p *auth.Principal, id string) (*Thread, error) {
	t, _, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if t.Status == store.TicketClosed {
		return s.Get(ctx, p, id)
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.SetTicketStatus(ctx, tx, t.ID, store.TicketClosed); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.close", t.ID, nil))
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, p, id)
}

// Escalate hands a customer's ticket from its reseller to the admin, with a note saying why if given.
func (s *Service) Escalate(ctx context.Context, c auth.Client, p *auth.Principal, id, why string) (*Ticket, error) {
	t, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if t.MergedInto != "" {
		return nil, errMerged
	}
	if sd != sideHandler || p.Login.Role != store.RoleReseller || t.HandlerID != p.Login.ID || t.OpenerRole != store.RoleUser {
		return nil, apperr.NewConflict("not_escalatable", "only a reseller can hand a customer's ticket to the admin")
	}
	var note *store.TicketMessage
	if strings.TrimSpace(why) != "" {
		text, err := cleanBody("why", why, MaxBody)
		if err != nil {
			return nil, err
		}
		note = &store.TicketMessage{ID: ids.New(), TicketID: t.ID, AuthorID: p.Login.ID, AuthorRole: p.Login.Role, AuthorName: p.Login.Username, Body: text, Note: true}
	}
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if note != nil {
			if err := store.InsertTicketMessage(ctx, tx, note, t.Status); err != nil {
				return err
			}
		}
		if err := store.EscalateTicket(ctx, tx, t.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.escalate", t.ID, nil))
	})
	if err != nil {
		return nil, err
	}
	if s.OnMessage != nil {
		if cur, err := s.db.TicketByID(ctx, t.ID); err == nil {
			s.OnMessage(ctx, Event{Ticket: *cur, Message: store.TicketMessage{AuthorRole: p.Login.Role, AuthorName: p.Login.Username, Body: strings.TrimSpace(why)}, ToHandle: true})
		}
	}
	// The ticket has left the caller's inbox, so only its summary is returned.
	cur, err := s.db.TicketByID(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	v := s.view(ctx, p, cur)
	return &v, nil
}
