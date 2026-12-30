package tickets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/mail"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
)

// The support desk (ADR-0213): departments, priority, assignment, more statuses, files, canned replies, tickets by email and a
// report. A department and a canned reply belong to the side that answers: the admin (owner "") or a reseller.

// Desk bounds.
const (
	MaxDepartments = 20
	MaxCanned      = 100
	MaxFiles       = 3
	MaxFileSize    = 2 << 20
)

// Priorities are the ticket priorities, lowest first.
var Priorities = []string{"low", "normal", "high", "urgent"}

// Department routes tickets; mail for a new one goes to its address when it has one.
type Department struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Canned is a reply the answering side keeps to paste.
type Canned struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Assignee is someone a ticket can be given to: an admin or a staff login.
type Assignee struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Options is what the caller can choose: the departments to open a ticket in, and, on the answering side, its departments,
// canned replies and the people to assign to.
type Options struct {
	Open        []Department `json:"open"`
	Departments []Department `json:"departments"`
	Canned      []Canned     `json:"canned"`
	Assignees   []Assignee   `json:"assignees"`
	Priorities  []string     `json:"priorities"`
	// Inbound: the admin made a secret for tickets by email.
	Inbound bool `json:"inbound"`
}

// File is a file sent with a message.
type File struct {
	Name string `json:"name"`
	Data []byte `json:"data"` // base64 in JSON
}

// FileInfo describes a file of a message.
type FileInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int    `json:"size"`
}

// deskOwner is the owner of the departments and canned replies the caller manages: the admin's are "", a reseller's its id.
func deskOwner(p *auth.Principal) (string, bool) {
	if p == nil {
		return "", false
	}
	switch p.Login.Role {
	case store.RoleAdmin:
		return "", true
	case store.RoleReseller:
		return p.Login.ID, true
	}
	return "", false
}

func (s *Service) departments(ctx context.Context, owner string) ([]Department, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, name, email FROM ticket_departments WHERE owner_id = ? ORDER BY position, rowid`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Department{}
	for rows.Next() {
		var d Department
		if err := rows.Scan(&d.ID, &d.Name, &d.Email); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Service) canned(ctx context.Context, owner string) ([]Canned, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, title, body FROM ticket_canned WHERE owner_id = ? ORDER BY position, rowid`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Canned{}
	for rows.Next() {
		var c Canned
		if err := rows.Scan(&c.ID, &c.Title, &c.Body); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) assignees(ctx context.Context) ([]Assignee, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, username FROM logins WHERE role = 'admin' AND status = 'active' ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Assignee{}
	for rows.Next() {
		var a Assignee
		if err := rows.Scan(&a.ID, &a.Name); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// handlerFor is who answers the caller's new tickets: a customer's reseller (or the admin, ""), a reseller's the admin.
func (s *Service) handlerFor(ctx context.Context, p *auth.Principal) (string, error) {
	switch p.Login.Role {
	case store.RoleUser:
		if p.Login.AccountID == "" {
			return "", apperr.ErrForbidden
		}
		a, err := s.db.AccountByID(ctx, p.Login.AccountID)
		if err != nil {
			return "", err
		}
		return a.OwnerID, nil
	case store.RoleReseller:
		return "", nil
	}
	return "", apperr.ErrForbidden
}

// Options returns what the caller can choose.
func (s *Service) Options(ctx context.Context, p *auth.Principal) (Options, error) {
	out := Options{Open: []Department{}, Departments: []Department{}, Canned: []Canned{}, Assignees: []Assignee{}, Priorities: Priorities}
	if p == nil {
		return out, apperr.ErrForbidden
	}
	var err error
	if h, herr := s.handlerFor(ctx, p); herr == nil {
		if out.Open, err = s.departments(ctx, h); err != nil {
			return out, err
		}
	}
	owner, ok := deskOwner(p)
	if !ok {
		return out, nil
	}
	if out.Departments, err = s.departments(ctx, owner); err != nil {
		return out, err
	}
	if out.Canned, err = s.canned(ctx, owner); err != nil {
		return out, err
	}
	if p.Login.Role == store.RoleAdmin {
		out.Inbound = s.InboundSecret(ctx) != ""
		out.Assignees, err = s.assignees(ctx)
	}
	return out, err
}

// DeskInput replaces the caller's departments and canned replies. An item keeps its id when it has one.
type DeskInput struct {
	Departments []Department `json:"departments"`
	Canned      []Canned     `json:"canned"`
}

func oneLine(field, v string, limit int) (string, error) {
	v = strings.Join(strings.Fields(v), " ")
	if v == "" || utf8.RuneCountInString(v) > limit || strings.ContainsFunc(v, unicode.IsControl) {
		return "", bad(field, "1 to "+strconv.Itoa(limit)+" characters on one line")
	}
	return v, nil
}

// SetDesk saves the caller's departments and canned replies.
func (s *Service) SetDesk(ctx context.Context, c auth.Client, p *auth.Principal, in DeskInput) (Options, error) {
	owner, ok := deskOwner(p)
	if !ok {
		return Options{}, apperr.ErrForbidden
	}
	if len(in.Departments) > MaxDepartments {
		return Options{}, bad("departments", "at most 20")
	}
	if len(in.Canned) > MaxCanned {
		return Options{}, bad("canned", "at most 100")
	}
	seen := map[string]bool{}
	for i := range in.Departments {
		d := &in.Departments[i]
		var err error
		if d.Name, err = oneLine("departments", d.Name, 60); err != nil {
			return Options{}, err
		}
		if seen[strings.ToLower(d.Name)] {
			return Options{}, bad("departments", "two departments are called "+d.Name)
		}
		seen[strings.ToLower(d.Name)] = true
		if d.Email = strings.TrimSpace(d.Email); d.Email != "" {
			if a, err := mail.ParseAddress(d.Email); err != nil || a.Address != d.Email {
				return Options{}, bad("departments", "not an email address: "+d.Email)
			}
		}
	}
	for i := range in.Canned {
		cr := &in.Canned[i]
		var err error
		if cr.Title, err = oneLine("canned", cr.Title, 80); err != nil {
			return Options{}, err
		}
		if cr.Body, err = cleanBody("canned", cr.Body, MaxBody); err != nil {
			return Options{}, err
		}
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		for _, t := range []string{"ticket_departments", "ticket_canned"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE owner_id = ?`, owner); err != nil { //nolint:gosec // G202: fixed table names
				return err
			}
		}
		for i, d := range in.Departments {
			if d.ID == "" {
				d.ID = ids.New()
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_departments (id, owner_id, name, email, position) VALUES (?, ?, ?, ?, ?)`, d.ID, owner, d.Name, d.Email, i); err != nil {
				return err
			}
		}
		for i, cr := range in.Canned {
			if cr.ID == "" {
				cr.ID = ids.New()
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_canned (id, owner_id, title, body, position) VALUES (?, ?, ?, ?, ?)`, cr.ID, owner, cr.Title, cr.Body, i); err != nil {
				return err
			}
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.desk", owner, map[string]any{"departments": len(in.Departments), "canned": len(in.Canned)}))
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Options{}, bad("departments", "an id is used twice")
		}
		return Options{}, err
	}
	return s.Options(ctx, p)
}

// departmentOf checks that a department belongs to the side that answers the ticket.
func (s *Service) departmentOf(ctx context.Context, handler, id string) error {
	if id == "" {
		return nil
	}
	var n int
	if err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM ticket_departments WHERE id = ? AND owner_id = ?`, id, handler).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return bad("department_id", "no such department")
	}
	return nil
}

func validPriority(v string) bool {
	for _, p := range Priorities {
		if p == v {
			return true
		}
	}
	return false
}

// UpdateInput changes a ticket on the answering side. A nil field stays.
type UpdateInput struct {
	Priority     *string `json:"priority,omitempty"`
	DepartmentID *string `json:"department_id,omitempty"`
	AssigneeID   *string `json:"assignee_id,omitempty"`
	Status       *string `json:"status,omitempty"` // open, answered, on_hold, in_progress, closed
}

// Update changes a ticket's priority, department, assignee or status. The answering side may change all of them; the opener
// may only reopen a closed ticket (status open).
func (s *Service) Update(ctx context.Context, c auth.Client, p *auth.Principal, id string, in UpdateInput) (*Thread, error) {
	t, sd, err := s.load(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if t.MergedInto != "" {
		return nil, errMerged
	}
	if sd != sideHandler {
		if in.Priority != nil || in.DepartmentID != nil || in.AssigneeID != nil || in.Status == nil || *in.Status != store.TicketOpen || t.Status != store.TicketClosed {
			return nil, apperr.ErrForbidden
		}
	}
	sets, args, details := []string{}, []any{}, map[string]any{}
	if in.Priority != nil {
		if !validPriority(*in.Priority) {
			return nil, bad("priority", "low, normal, high or urgent")
		}
		sets, args, details["priority"] = append(sets, "priority = ?"), append(args, *in.Priority), *in.Priority
	}
	if in.DepartmentID != nil {
		if err := s.departmentOf(ctx, t.HandlerID, *in.DepartmentID); err != nil {
			return nil, err
		}
		sets, args, details["department_id"] = append(sets, "department_id = ?"), append(args, *in.DepartmentID), *in.DepartmentID
	}
	var assigned string
	if in.AssigneeID != nil {
		if a := *in.AssigneeID; a != "" {
			l, err := s.db.LoginByID(ctx, a)
			if err != nil || l.Role != store.RoleAdmin || t.HandlerID != "" {
				return nil, bad("assignee_id", "tickets the admin answers can be given to an admin or a staff login")
			}
			if a != t.AssigneeID {
				assigned = a
			}
		}
		sets, args, details["assignee_id"] = append(sets, "assignee_id = ?"), append(args, *in.AssigneeID), *in.AssigneeID
	}
	if in.Status != nil {
		st := *in.Status
		switch st {
		case store.TicketOpen, store.TicketAnswered, store.TicketOnHold, store.TicketInProgress, store.TicketClosed:
		default:
			return nil, bad("status", "open, answered, on_hold, in_progress or closed")
		}
		now := store.FormatTime(time.Now())
		sets = append(sets, "status = ?", "closed_at = CASE WHEN ? = 'closed' THEN COALESCE(closed_at, ?) ELSE NULL END")
		args, details["status"] = append(args, st, st, now), st
	}
	if len(sets) == 0 {
		return s.Get(ctx, p, id)
	}
	sets = append(sets, "updated_at = ?")
	args = append(args, store.FormatTime(time.Now()), t.ID)
	err = s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE tickets SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil { //nolint:gosec // G202: fixed columns, placeholders
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "ticket.update", t.ID, details))
	})
	if err != nil {
		return nil, err
	}
	if assigned != "" && s.OnAssign != nil {
		if cur, err := s.db.TicketByID(ctx, t.ID); err == nil {
			s.OnAssign(ctx, *cur, assigned)
		}
	}
	return s.Get(ctx, p, id)
}

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N} ._()+-]`)

// cleanFiles checks the files of a message: at most three of 2 MiB, with a plain name.
func cleanFiles(fs []File) ([]File, error) {
	if len(fs) > MaxFiles {
		return nil, bad("files", "at most 3 files")
	}
	out := make([]File, 0, len(fs))
	for _, f := range fs {
		name := strings.TrimSpace(unsafeName.ReplaceAllString(filepath.Base(strings.ReplaceAll(f.Name, `\`, "/")), "_"))
		if name == "" || name == "." || name == ".." {
			name = "file"
		}
		if r := []rune(name); len(r) > 100 {
			name = string(r[len(r)-100:])
		}
		if len(f.Data) == 0 || len(f.Data) > MaxFileSize {
			return nil, bad("files", name+": 1 byte to 2 MiB")
		}
		out = append(out, File{Name: name, Data: f.Data})
	}
	return out, nil
}

func insertFiles(ctx context.Context, tx *sql.Tx, ticketID, messageID string, fs []File) error {
	for _, f := range fs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ticket_attachments (id, ticket_id, message_id, name, size, data) VALUES (?, ?, ?, ?, ?, ?)`,
			ids.New(), ticketID, messageID, f.Name, len(f.Data), f.Data); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) filesOf(ctx context.Context, ticketID string) (map[string][]FileInfo, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT id, message_id, name, size FROM ticket_attachments WHERE ticket_id = ? ORDER BY rowid`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]FileInfo{}
	for rows.Next() {
		var f FileInfo
		var m string
		if err := rows.Scan(&f.ID, &m, &f.Name, &f.Size); err != nil {
			return nil, err
		}
		out[m] = append(out[m], f)
	}
	return out, rows.Err()
}

// Attachment returns a file of a ticket the caller can read; the files of a note only to the answering side.
func (s *Service) Attachment(ctx context.Context, p *auth.Principal, ticketID, fileID string) (string, []byte, error) {
	_, sd, err := s.load(ctx, p, ticketID)
	if err != nil {
		return "", nil, err
	}
	var name string
	var data []byte
	var note int
	err = s.db.R.QueryRowContext(ctx, `SELECT a.name, a.data, m.note FROM ticket_attachments a JOIN ticket_messages m ON m.id = a.message_id
		WHERE a.id = ? AND a.ticket_id = ?`, fileID, ticketID).Scan(&name, &data, &note)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && note != 0 && sd != sideHandler) {
		return "", nil, store.ErrNotFound
	}
	return name, data, err
}

// InboundMail is a mail sent to the support address, passed on by the mail system or a mail provider's inbound hook.
type InboundMail struct {
	From    string `json:"from"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

var ticketRef = regexp.MustCompile(`\[#([0-9A-Za-z]{10,40})\]`)

// Inbound turns a mail into a ticket, or into a reply when its subject carries "[#<ticket id>]" of a ticket the sender is on.
// The sender is the one customer or reseller login with that address; mail from anyone else is refused.
func (s *Service) Inbound(ctx context.Context, c auth.Client, in InboundMail) (*Thread, error) {
	a, err := mail.ParseAddress(in.From)
	if err != nil {
		return nil, bad("from", "not an email address")
	}
	rows, err := s.db.R.QueryContext(ctx, `SELECT id FROM logins WHERE lower(email) = lower(?) AND role IN ('user', 'reseller') AND status = 'active' LIMIT 2`, a.Address)
	if err != nil {
		return nil, err
	}
	var found []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		found = append(found, id)
	}
	rows.Close()
	if len(found) != 1 {
		return nil, apperr.NewConflict("unknown_sender", "no single customer or reseller has this address")
	}
	l, err := s.db.LoginByID(ctx, found[0])
	if err != nil {
		return nil, err
	}
	p := &auth.Principal{Login: l, Session: &store.Session{}}
	if m := ticketRef.FindStringSubmatch(in.Subject); m != nil {
		if th, err := s.reply(ctx, c, p, m[1], in.Body, false, nil, "email"); err == nil || !errors.Is(err, store.ErrNotFound) {
			return th, err
		}
	}
	subject := strings.TrimSpace(ticketRef.ReplaceAllString(in.Subject, ""))
	if utf8.RuneCountInString(subject) < MinSubject {
		subject = "Mail from " + a.Address
	}
	if r := []rune(subject); len(r) > MaxSubject {
		subject = string(r[:MaxSubject])
	}
	return s.create(ctx, c, p, CreateInput{Subject: subject, Body: in.Body}, "email")
}

// Report sums up the tickets the caller answers: by status, priority and department, opened per day over 30 days, and the
// median time to the first answer.
type Report struct {
	ByStatus     map[string]int `json:"by_status"`
	ByPriority   map[string]int `json:"by_priority"`
	ByDepartment map[string]int `json:"by_department"` // by department name; "" is none
	Opened       []DayCount     `json:"opened"`
	// FirstAnswerMinutes is the median minutes from opening to the answering side's first reply, over the last 30 days.
	FirstAnswerMinutes int `json:"first_answer_minutes"`
	Answered           int `json:"answered"`
	// Rating is the average of the last 30 days' ratings, 0 without any; Rated is how many there were (ADR-0250).
	Rating float64 `json:"rating"`
	Rated  int     `json:"rated"`
}

// DayCount is a number of tickets on a day.
type DayCount struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

// Report returns the caller's report: the admin's covers every ticket the admin answers, a reseller's its own.
func (s *Service) Report(ctx context.Context, p *auth.Principal) (*Report, error) {
	owner, ok := deskOwner(p)
	if !ok {
		return nil, apperr.ErrForbidden
	}
	out := &Report{ByStatus: map[string]int{}, ByPriority: map[string]int{}, ByDepartment: map[string]int{}, Opened: []DayCount{}}
	group := func(q string, into map[string]int) error {
		rows, err := s.db.R.QueryContext(ctx, q, owner)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				return err
			}
			into[k] = n
		}
		return rows.Err()
	}
	if err := group(`SELECT status, COUNT(*) FROM tickets WHERE handler_id = ? GROUP BY status`, out.ByStatus); err != nil {
		return nil, err
	}
	if err := group(`SELECT priority, COUNT(*) FROM tickets WHERE handler_id = ? AND status != 'closed' GROUP BY priority`, out.ByPriority); err != nil {
		return nil, err
	}
	if err := group(`SELECT COALESCE(d.name, ''), COUNT(*) FROM tickets t LEFT JOIN ticket_departments d ON d.id = t.department_id
		WHERE t.handler_id = ? AND t.status != 'closed' GROUP BY 1`, out.ByDepartment); err != nil {
		return nil, err
	}
	since := time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339)
	rows, err := s.db.R.QueryContext(ctx, `SELECT substr(created_at, 1, 10), COUNT(*) FROM tickets WHERE handler_id = ? AND created_at >= ? GROUP BY 1 ORDER BY 1`, owner, since)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d DayCount
		if err := rows.Scan(&d.Day, &d.Count); err != nil {
			rows.Close()
			return nil, err
		}
		out.Opened = append(out.Opened, d)
	}
	rows.Close()
	rows, err = s.db.R.QueryContext(ctx, `SELECT t.created_at, (SELECT MIN(m.created_at) FROM ticket_messages m WHERE m.ticket_id = t.id AND m.note = 0 AND m.author_id != t.opener_id
		AND m.author_role != 'user') FROM tickets t WHERE t.handler_id = ? AND t.created_at >= ?`, owner, since)
	if err != nil {
		return nil, err
	}
	var mins []int
	for rows.Next() {
		var a string
		var b sql.NullString
		if err := rows.Scan(&a, &b); err != nil {
			rows.Close()
			return nil, err
		}
		if !b.Valid {
			continue
		}
		ta, e1 := store.ParseTime(a)
		tb, e2 := store.ParseTime(b.String)
		if e1 == nil && e2 == nil {
			mins = append(mins, int(tb.Sub(ta).Minutes()))
		}
	}
	rows.Close()
	if err := s.db.R.QueryRowContext(ctx, `SELECT COALESCE(ROUND(AVG(rating), 1), 0), COUNT(*) FROM tickets WHERE handler_id = ? AND rating > 0 AND updated_at >= ?`, owner, since).Scan(&out.Rating, &out.Rated); err != nil {
		return nil, err
	}
	out.Answered = len(mins)
	if len(mins) > 0 {
		slices.Sort(mins)
		out.FirstAnswerMinutes = mins[len(mins)/2]
	}
	return out, nil
}

const inboundKey = "tickets.inbound_secret"

// NewInboundSecret makes a new secret for the inbound mail hook and returns it; the old one stops working. Admins only.
func (s *Service) NewInboundSecret(ctx context.Context, c auth.Client, p *auth.Principal) (string, error) {
	if p == nil || p.Login.Role != store.RoleAdmin {
		return "", apperr.ErrForbidden
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	secret := hex.EncodeToString(b)
	if err := s.db.SetSetting(ctx, inboundKey, secret); err != nil {
		return "", err
	}
	if err := s.audit.Record(ctx, event(c, p, "ticket.inbound_secret", "", nil)); err != nil {
		return "", err
	}
	return secret, nil
}

// InboundSecret is the secret inbound mail is signed with, "" when none was made.
func (s *Service) InboundSecret(ctx context.Context) string {
	var v string
	_ = s.db.GetSetting(ctx, inboundKey, &v)
	return v
}
