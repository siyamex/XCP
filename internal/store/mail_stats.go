package store

import (
	"context"
	"encoding/json"
	"time"
)

// MailStat is a count of deliveries of one domain and status over a period.
type MailStat struct {
	Domain string
	Status string
	Local  bool // received: delivered into a mailbox of this server
	Count  int64
}

// MailStatsBySender counts the deliveries since a time by the domain of the sender and the status.
func (db *DB) MailStatsBySender(ctx context.Context, since time.Time) ([]MailStat, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT sender_domain, status, COUNT(*) FROM mail_deliveries
		WHERE at >= ? AND sender_domain <> '' GROUP BY sender_domain, status`, FormatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailStat
	for rows.Next() {
		var s MailStat
		if err := rows.Scan(&s.Domain, &s.Status, &s.Count); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MailStatsByRecipient counts the deliveries since a time by the domain of the
// recipient and the status; Local tells a delivery into a mailbox here.
func (db *DB) MailStatsByRecipient(ctx context.Context, since time.Time) ([]MailStat, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT rcpt_domain, status, instr(relay, 'dovecot-lmtp') > 0, COUNT(*) FROM mail_deliveries
		WHERE at >= ? AND rcpt_domain <> '' GROUP BY rcpt_domain, status, instr(relay, 'dovecot-lmtp') > 0`, FormatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailStat
	for rows.Next() {
		var s MailStat
		if err := rows.Scan(&s.Domain, &s.Status, &s.Local, &s.Count); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MailSender is what one sending address did over a period.
type MailSender struct {
	Address                      string
	Domain                       string
	Sent, Bounced, Deferred, Rej int64
}

// TopMailSenders returns the addresses at the given domains that sent the
// most since a time (by deliveries sent), then by every kind of delivery.
func (db *DB) TopMailSenders(ctx context.Context, domains []string, since time.Time, limit int) ([]MailSender, error) {
	js, err := json.Marshal(domains)
	if err != nil {
		return nil, err
	}
	rows, err := db.R.QueryContext(ctx, `SELECT lower(sender), sender_domain,
			SUM(status = 'sent'), SUM(status IN ('bounced', 'expired')), SUM(status = 'deferred'), SUM(status = 'rejected')
		FROM mail_deliveries
		WHERE at >= ? AND sender <> '' AND sender_domain IN (SELECT value FROM json_each(?))
		GROUP BY lower(sender), sender_domain
		ORDER BY SUM(status = 'sent') DESC, COUNT(*) DESC, lower(sender) LIMIT ?`, FormatTime(since), string(js), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailSender
	for rows.Next() {
		var s MailSender
		if err := rows.Scan(&s.Address, &s.Domain, &s.Sent, &s.Bounced, &s.Deferred, &s.Rej); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// DomainOwners maps every domain name to the account it belongs to.
func (db *DB) DomainOwners(ctx context.Context) (map[string]string, error) {
	rows, err := db.R.QueryContext(ctx, `SELECT lower(name), account_id FROM domains WHERE name NOT LIKE '*.%'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var n, a string
		if err := rows.Scan(&n, &a); err != nil {
			return nil, err
		}
		out[n] = a
	}
	return out, rows.Err()
}
