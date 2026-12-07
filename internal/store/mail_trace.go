package store

import "context"

// DomainByName returns a domain of any account by its name.
func (db *DB) DomainByName(ctx context.Context, name string) (*Domain, error) {
	return scanDomain(db.R.QueryRowContext(ctx, `SELECT `+domainColumns+` FROM domains WHERE name = ?`, name))
}

// MailboxAt returns the mailbox with a local part at a domain.
func (db *DB) MailboxAt(ctx context.Context, domainID, local string) (*Mailbox, error) {
	return scanMailbox(db.R.QueryRowContext(ctx, `SELECT `+mailboxColumns+` FROM mailboxes WHERE domain_id = ? AND local_part = ?`, domainID, local))
}

// ForwarderAt returns the forwarder with a local part at a domain.
func (db *DB) ForwarderAt(ctx context.Context, domainID, local string) (*Forwarder, error) {
	return scanForwarder(db.R.QueryRowContext(ctx, `SELECT `+forwarderColumns+` FROM mail_forwarders WHERE domain_id = ? AND local_part = ?`, domainID, local))
}

// MailDomainOf returns a domain's mail settings; the zero value when it has none.
func (db *DB) MailDomainOf(ctx context.Context, domainID string) (MailDomain, error) {
	a, err := db.AccountOfDomain(ctx, domainID)
	if err != nil {
		return MailDomain{}, err
	}
	all, err := AccountMailDomains(ctx, db.R, a)
	if err != nil {
		return MailDomain{}, err
	}
	return all[domainID], nil
}

// AccountOfDomain returns the ID of the account a domain belongs to.
func (db *DB) AccountOfDomain(ctx context.Context, domainID string) (string, error) {
	var id string
	err := db.R.QueryRowContext(ctx, `SELECT account_id FROM domains WHERE id = ?`, domainID).Scan(&id)
	if err != nil {
		return "", ErrNotFound
	}
	return id, nil
}
