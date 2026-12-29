package mail

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Bulk import of mailboxes and forwarders from a CSV text (USR-MAIL-15,
// ADR-0072). Everything is checked first, with the rules of the single
// forms; the file is applied as a whole or not at all, in one transaction
// and with one apply job.

// Limits of an import.
const (
	MaxImportBytes     = 128 << 10
	MaxImportRows      = 200
	MaxImportMailboxes = 100 // each one is an Argon2id hash
	importHashWorkers  = 4
)

// ImportInput is a CSV text to import.
type ImportInput struct {
	CSV    string `json:"csv"`
	DryRun bool   `json:"dry_run"` // check and report, change nothing
	Update bool   `json:"update"`  // change addresses that exist already instead of refusing them (ADR-0243)
}

// ImportRow is what became of one row.
type ImportRow struct {
	Line    int    `json:"line"` // in the text, the header being line 1
	Type    string `json:"type"` // mailbox or forwarder
	Address string `json:"address"`
	Status  string `json:"status"`           // ok (would be made or changed), created, updated, error
	Update  bool   `json:"update,omitempty"` // the address exists: the row changes it
	Error   string `json:"error,omitempty"`
	// Password is the one made for a mailbox that had none. It is shown once,
	// in the answer to the import that made it.
	Password string `json:"password,omitempty"`
}

// ImportResult is the answer to an import.
type ImportResult struct {
	Applied    bool        `json:"applied"` // the rows were made
	DryRun     bool        `json:"dry_run"`
	Mailboxes  int         `json:"mailboxes"`
	Forwarders int         `json:"forwarders"`
	Updated    int         `json:"updated"` // of both kinds, not counted in the two above
	Errors     int         `json:"errors"`
	Rows       []ImportRow `json:"rows"`
	JobID      string      `json:"job_id,omitempty"`
}

// importColumns are the columns a file may have, by every name they go by.
var importColumns = map[string]string{
	"type": "type", "address": "address", "email": "address", "password": "password",
	"quota_mb": "quota_mb", "quota": "quota_mb", "to": "to", "forward_to": "to", "reject": "reject",
}

// planned is a row that passed its checks.
type planned struct {
	row       *ImportRow
	domain    *store.Domain
	mailbox   *store.Mailbox
	forwarder *store.Forwarder
	password  string // to hash
	update    bool   // the mailbox or forwarder exists
	setQuota  bool   // of an existing mailbox
}

func importError(rows []ImportRow, i int, format string, args ...any) {
	rows[i].Status, rows[i].Error = "error", fmt.Sprintf(format, args...)
}

// splitList splits the values of a cell: separated by semicolons or white space.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == ' ' || r == '\t' || r == '\n' })
}

// generatePassword makes a password that meets the server's rules.
func generatePassword() (string, error) {
	const (
		lower  = "abcdefghijkmnopqrstuvwxyz"
		upper  = "ABCDEFGHJKLMNPQRSTUVWXYZ"
		digits = "23456789"
		other  = "-_.+="
	)
	all := lower + upper + digits + other
	pick := func(set string) (byte, error) {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			return 0, err
		}
		return set[n.Int64()], nil
	}
	for _, size := range []int{24, 64, 128} {
		b := make([]byte, size)
		for i := range b {
			c, err := pick(all)
			if err != nil {
				return "", err
			}
			b[i] = c
		}
		// One of each kind, so that any rule about character types is met.
		for i, set := range []string{lower, upper, digits, other} {
			c, err := pick(set)
			if err != nil {
				return "", err
			}
			b[i] = c
		}
		// Shuffle the first four into the rest.
		for i := range 4 {
			j, err := rand.Int(rand.Reader, big.NewInt(int64(size)))
			if err != nil {
				return "", err
			}
			b[i], b[j.Int64()] = b[j.Int64()], b[i]
		}
		if validate.Password(string(b)) == nil {
			return string(b), nil
		}
	}
	return "", errors.New("mail: no generated password meets the server's password rules")
}

// ImportCSV checks a CSV text of mailboxes and forwarders and, unless it is a
// dry run and every row passed, makes them all. The columns are type
// (mailbox or forwarder; by default a forwarder when it forwards or rejects),
// address, and for mailboxes password (empty: one is made and shown once)
// and quota_mb, and for forwarders to (addresses separated by semicolons)
// or reject (a message). With Update, a row of an address that exists
// changes it: a forwarder's targets are replaced, and a mailbox gets the
// password and quota that are given, and keeps what is left empty.
func (s *Service) ImportCSV(ctx context.Context, c auth.Client, p *auth.Principal, accountID string, in ImportInput) (ImportResult, error) {
	a, lim, err := s.forChange(ctx, p, accountID)
	if err != nil {
		return ImportResult{}, err
	}
	if len(in.CSV) > MaxImportBytes {
		return ImportResult{}, badField("csv", validate.CodeTooLong, fmt.Sprintf("at most %d KB", MaxImportBytes>>10))
	}
	header, records, err := parseImport(in.CSV)
	if err != nil {
		return ImportResult{}, badField("csv", validate.CodeFormat, err.Error())
	}
	res := ImportResult{DryRun: in.DryRun, Rows: make([]ImportRow, len(records))}

	ds, err := s.db.ListDomains(ctx, a.ID)
	if err != nil {
		return res, err
	}
	byName := map[string]*store.Domain{}
	for i := range ds {
		if d := &ds[i]; !strings.HasPrefix(d.Name, "*.") && d.Kind != store.DomainAlias {
			byName[strings.ToLower(d.Name)] = d
		}
	}
	boxes, err := store.AccountMailboxes(ctx, s.db.R, a.ID)
	if err != nil {
		return res, err
	}
	fwds, err := store.AccountForwarders(ctx, s.db.R, a.ID)
	if err != nil {
		return res, err
	}
	type key struct{ domain, local string }
	haveBox, haveFwd, rejects := map[key]bool{}, map[key]bool{}, map[key]bool{}
	oldBox, oldFwd := map[key]string{}, map[key]string{} // IDs of what a row may still change
	for _, m := range boxes {
		haveBox[key{m.DomainID, m.LocalPart}] = true
		if in.Update {
			oldBox[key{m.DomainID, m.LocalPart}] = m.ID
		}
	}
	for _, f := range fwds {
		haveFwd[key{f.DomainID, f.LocalPart}] = true
		if in.Update {
			oldFwd[key{f.DomainID, f.LocalPart}] = f.ID
		}
		if f.FailMessage != "" {
			rejects[key{f.DomainID, f.LocalPart}] = true
		}
	}
	newBox, newFwd, hashes := 0, 0, 0
	var plan []planned
	for i, rec := range records {
		row := &res.Rows[i]
		row.Line, row.Status = i+2, "ok"
		cell := func(col string) string {
			if j, ok := header[col]; ok && j < len(rec) {
				return strings.TrimSpace(rec[j])
			}
			return ""
		}
		row.Type = strings.ToLower(cell("type"))
		if row.Type == "" {
			row.Type = "mailbox"
			if cell("to") != "" || cell("reject") != "" {
				row.Type = "forwarder"
			}
		}
		address := strings.ToLower(cell("address"))
		row.Address = address
		if row.Type != "mailbox" && row.Type != "forwarder" {
			importError(res.Rows, i, "the type is mailbox or forwarder")
			continue
		}
		at := strings.LastIndex(address, "@")
		if at < 1 {
			importError(res.Rows, i, "the address is like name@example.com")
			continue
		}
		d := byName[address[at+1:]]
		if d == nil {
			importError(res.Rows, i, "%s is not one of the account's domains that can have mail", address[at+1:])
			continue
		}
		local, err := validate.MailboxName(address[:at])
		if err != nil {
			importError(res.Rows, i, "%v", err)
			continue
		}
		k := key{d.ID, local}
		pl := planned{row: row, domain: d}
		switch row.Type {
		case "mailbox":
			if cell("to") != "" || cell("reject") != "" {
				importError(res.Rows, i, "a mailbox has no to or reject: make a forwarder for that")
				continue
			}
			m := &store.Mailbox{ID: ids.New(), DomainID: d.ID, LocalPart: local, CanLogin: true, CanReceive: true, CanSend: true}
			if q := cell("quota_mb"); q != "" {
				n, err := strconv.ParseInt(q, 10, 64)
				if err != nil {
					importError(res.Rows, i, "the quota is a whole number of MB")
					continue
				}
				m.QuotaMB, pl.setQuota = n, true
			}
			if id := oldBox[k]; id != "" {
				m.ID, pl.update = id, true
			}
			if !pl.update || pl.setQuota {
				if m.QuotaMB, err = quota(m.QuotaMB, lim); err != nil {
					importError(res.Rows, i, "%v", err)
					continue
				}
			}
			if pw := cell("password"); pw != "" {
				if err := validate.Password(pw); err != nil {
					importError(res.Rows, i, "%v", err)
					continue
				}
				pl.password = pw
			}
			switch {
			case haveBox[k] && !pl.update:
				importError(res.Rows, i, "%s exists already", address)
				continue
			case rejects[k]:
				importError(res.Rows, i, "this address rejects its mail; remove that forwarder first")
				continue
			case !pl.update && lim.Mailboxes != nil && int64(len(boxes)+newBox) >= *lim.Mailboxes:
				importError(res.Rows, i, "the package allows no more mailboxes")
				continue
			case hashes >= MaxImportMailboxes && (!pl.update || pl.password != ""):
				importError(res.Rows, i, "an import makes at most %d mailboxes or passwords: do the rest in another", MaxImportMailboxes)
				continue
			}
			haveBox[k] = true
			delete(oldBox, k) // a second row for it is a repeat
			if !pl.update {
				newBox++
			}
			if !pl.update || pl.password != "" {
				hashes++
			}
			pl.mailbox = m
		case "forwarder":
			if cell("password") != "" || cell("quota_mb") != "" {
				importError(res.Rows, i, "a forwarder has no password or quota")
				continue
			}
			f := &store.Forwarder{ID: ids.New(), DomainID: d.ID, LocalPart: local}
			to, reject := splitList(cell("to")), cell("reject")
			switch {
			case len(to) > 0 && reject != "":
				importError(res.Rows, i, "a forwarder either forwards or rejects")
				continue
			case reject != "":
				if len(reject) > 200 || strings.ContainsFunc(reject, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
					importError(res.Rows, i, "the message is one line of plain text, at most 200 characters")
					continue
				}
				f.FailMessage = reject
			default:
				if f.Destinations, err = targets("to", to); err != nil {
					importError(res.Rows, i, "%v", err)
					continue
				}
			}
			if id := oldFwd[k]; id != "" {
				f.ID, pl.update = id, true
			}
			switch {
			case haveFwd[k] && !pl.update:
				importError(res.Rows, i, "%s has a forwarder already", address)
				continue
			case f.FailMessage != "" && haveBox[k]:
				importError(res.Rows, i, "a mailbox has this address; it cannot also reject its mail")
				continue
			case !pl.update && lim.Forwarders != nil && int64(len(fwds)+newFwd) >= *lim.Forwarders:
				importError(res.Rows, i, "the package allows no more forwarders")
				continue
			}
			haveFwd[k] = true
			delete(oldFwd, k)
			rejects[k] = f.FailMessage != ""
			if !pl.update {
				newFwd++
			}
			pl.forwarder = f
		}
		if pl.update {
			row.Update = true
			res.Updated++
		}
		plan = append(plan, pl)
	}
	for _, r := range res.Rows {
		if r.Status == "error" {
			res.Errors++
		}
	}
	res.Mailboxes, res.Forwarders = newBox, newFwd
	if res.Errors > 0 || in.DryRun || len(plan) == 0 {
		if len(plan) == 0 && res.Errors == 0 {
			return res, badField("csv", validate.CodeRequired, "the text has no rows")
		}
		return res, nil
	}
	return s.applyImport(ctx, c, p, a, plan, res)
}

// applyImport makes the checked rows, all or none.
func (s *Service) applyImport(ctx context.Context, c auth.Client, p *auth.Principal, a *store.Account, plan []planned, res ImportResult) (ImportResult, error) {
	// The passwords first, in parallel: they are slow, and a transaction should not wait for them.
	var wg sync.WaitGroup
	sem := make(chan struct{}, importHashWorkers)
	var mu sync.Mutex
	for i := range plan {
		pl := &plan[i]
		if pl.mailbox == nil || (pl.update && pl.password == "") {
			continue // nothing to hash: an existing mailbox keeps its password
		}
		generated := pl.password == ""
		if generated {
			pw, err := generatePassword()
			if err != nil {
				return res, err
			}
			pl.password = pw
			pl.row.Password = pw
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			h := HashPassword(pl.password)
			mu.Lock()
			pl.mailbox.PasswordHash = h
			mu.Unlock()
		}()
	}
	wg.Wait()
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		doms := map[string]*store.Domain{}
		current := map[string]store.Mailbox{} // as they are now: only what the file gives changes
		if res.Updated > 0 {
			boxes, err := store.AccountMailboxes(ctx, tx, a.ID)
			if err != nil {
				return err
			}
			for _, m := range boxes {
				current[m.ID] = m
			}
		}
		for _, pl := range plan {
			switch {
			case pl.mailbox != nil && pl.update:
				m, ok := current[pl.mailbox.ID]
				if !ok {
					return apperr.NewConflict("address_gone", pl.row.Address+" was removed meanwhile: nothing was imported")
				}
				if pl.setQuota {
					m.QuotaMB = pl.mailbox.QuotaMB
				}
				if pl.password != "" {
					m.PasswordHash = pl.mailbox.PasswordHash
				}
				if err := store.UpdateMailbox(ctx, tx, &m); err != nil {
					return err
				}
			case pl.forwarder != nil && pl.update:
				if err := store.DeleteForwarder(ctx, tx, pl.forwarder.ID); err != nil {
					if errors.Is(err, store.ErrNotFound) {
						return apperr.NewConflict("address_gone", pl.row.Address+" was removed meanwhile: nothing was imported")
					}
					return err
				}
				if err := store.InsertForwarder(ctx, tx, pl.forwarder); err != nil {
					return err
				}
			case pl.mailbox != nil:
				if err := store.InsertMailbox(ctx, tx, pl.mailbox); err != nil {
					if errors.Is(err, store.ErrConflict) {
						return apperr.NewConflict("address_taken", pl.row.Address+" was made meanwhile: nothing was imported")
					}
					return err
				}
			case pl.forwarder != nil:
				if err := store.InsertForwarder(ctx, tx, pl.forwarder); err != nil {
					if errors.Is(err, store.ErrConflict) {
						return apperr.NewConflict("address_taken", pl.row.Address+" was made meanwhile: nothing was imported")
					}
					return err
				}
			}
			doms[pl.domain.ID] = pl.domain
		}
		for _, d := range doms {
			if err := s.ensureMailDomain(ctx, tx, p.Login.ID, d); err != nil {
				return err
			}
		}
		var err error
		if res.JobID, err = s.EnqueueApply(ctx, tx, p.Login.ID, a.ID); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "mail.import", a.ID, "account", a.ID, map[string]any{
			"mailboxes": res.Mailboxes, "forwarders": res.Forwarders, "updated": res.Updated, // never the passwords
		}))
	})
	if err != nil {
		for i := range res.Rows {
			res.Rows[i].Password = "" // nothing was made: no password to show
		}
		return ImportResult{}, err
	}
	res.Applied = true
	for i := range res.Rows {
		if res.Rows[i].Status == "ok" {
			res.Rows[i].Status = "created"
			if res.Rows[i].Update {
				res.Rows[i].Status = "updated"
			}
		}
	}
	return res, nil
}

// parseImport reads the CSV text into its header (column name to index)
// and its rows. A semicolon or a tab may separate the columns instead of a
// comma, as a spreadsheet saves them in some countries.
func parseImport(text string) (map[string]int, [][]string, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	if strings.TrimSpace(text) == "" {
		return nil, nil, errors.New("the text is empty")
	}
	first, _, _ := strings.Cut(text, "\n")
	delim := ','
	switch {
	case strings.Count(first, ";") > strings.Count(first, ","):
		delim = ';'
	case strings.Count(first, "\t") > strings.Count(first, ","):
		delim = '\t'
	}
	r := csv.NewReader(strings.NewReader(text))
	r.Comma = delim
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	var rows [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue // an empty line
		}
		rows = append(rows, rec)
	}
	if len(rows) == 0 {
		return nil, nil, errors.New("the text is empty")
	}
	header := map[string]int{}
	for j, name := range rows[0] {
		name = strings.ToLower(strings.TrimSpace(name))
		col, ok := importColumns[name]
		if !ok {
			names := make([]string, 0, len(importColumns))
			for n := range importColumns {
				names = append(names, n)
			}
			slices.Sort(names)
			return nil, nil, fmt.Errorf("line 1: %q is not a column; the columns are %s", name, strings.Join(names, ", "))
		}
		if _, dup := header[col]; dup {
			return nil, nil, fmt.Errorf("line 1: the column %s is there twice", col)
		}
		header[col] = j
	}
	if _, ok := header["address"]; !ok {
		return nil, nil, errors.New("line 1: there is no address column")
	}
	if len(rows)-1 > MaxImportRows {
		return nil, nil, fmt.Errorf("at most %d rows in one import", MaxImportRows)
	}
	return header, rows[1:], nil
}
