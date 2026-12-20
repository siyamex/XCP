package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/validate"
)

// Mail client setup (USR-MAIL-12, ADR-0050): mail apps find the server's
// settings by themselves. Thunderbird asks
// /.well-known/autoconfig/mail/config-v1.1.xml (and autoconfig.<domain>),
// Outlook posts to /autodiscover/autodiscover.xml; Apache passes both, for
// every site, to AutoconfigHandler on AutoconfigAddr. Apple devices get a
// profile from the panel.

// AutoconfigAddr is where xcp-api answers mail apps, for Apache only.
const AutoconfigAddr = "127.0.0.1:2444"

// The ports mail apps use (the mail page shows the same).
const (
	portIMAP       = 993
	portPOP3       = 995
	portSubmission = 465 // SSL/TLS
	portStartTLS   = 587
)

func xmlText(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// hostedDomain reports whether a name is one of the server's domains.
func (s *Service) hostedDomain(ctx context.Context, name string) bool {
	var n int
	err := s.db.R.QueryRowContext(ctx, `SELECT COUNT(*) FROM domains WHERE name = ?`, name).Scan(&n)
	return err == nil && n > 0
}

// emailDomain checks an address and returns its domain.
func emailDomain(email string) (string, bool) {
	at := strings.LastIndexByte(email, '@')
	if at < 1 || len(email) > 254 {
		return "", false
	}
	d, err := validate.Domain(strings.ToLower(email[at+1:]))
	return d, err == nil
}

// ThunderbirdConfig is Thunderbird's autoconfig file for a domain of the
// server ("" email: Thunderbird fills in the address itself).
func (s *Service) ThunderbirdConfig(ctx context.Context, domain string) ([]byte, bool) {
	d, err := validate.Domain(strings.ToLower(domain))
	if err != nil || !s.hostedDomain(ctx, d) {
		return nil, false
	}
	host := xmlText(s.serverForDomain(ctx, d))
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<clientConfig version="1.1">
  <emailProvider id="%[1]s">
    <domain>%[1]s</domain>
    <displayName>%[1]s</displayName>
    <displayShortName>%[1]s</displayShortName>
`, xmlText(d))
	for _, srv := range []struct {
		tag, typ, socket string
		port             int
	}{
		{"incomingServer", "imap", "SSL", portIMAP},
		{"incomingServer", "pop3", "SSL", portPOP3},
		{"outgoingServer", "smtp", "SSL", portSubmission},
		{"outgoingServer", "smtp", "STARTTLS", portStartTLS},
	} {
		fmt.Fprintf(&b, `    <%s type="%s">
      <hostname>%s</hostname>
      <port>%d</port>
      <socketType>%s</socketType>
      <username>%%EMAILADDRESS%%</username>
      <authentication>password-cleartext</authentication>
    </%s>
`, srv.tag, srv.typ, host, srv.port, srv.socket, srv.tag)
	}
	b.WriteString("  </emailProvider>\n</clientConfig>\n")
	return []byte(b.String()), true
}

// autodiscoverRequest is Outlook's POX request.
type autodiscoverRequest struct {
	Request struct {
		EMailAddress string `xml:"EMailAddress"`
	} `xml:"Request"`
}

// OutlookAutodiscover answers Outlook's request for an address of one of
// the server's domains.
func (s *Service) OutlookAutodiscover(ctx context.Context, body []byte) ([]byte, bool) {
	var req autodiscoverRequest
	if err := xml.Unmarshal(body, &req); err != nil {
		return nil, false
	}
	email := strings.TrimSpace(req.Request.EMailAddress)
	d, ok := emailDomain(email)
	if !ok || !s.hostedDomain(ctx, d) {
		return nil, false
	}
	host, user := xmlText(s.serverForDomain(ctx, d)), xmlText(email)
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<Autodiscover xmlns="http://schemas.microsoft.com/exchange/autodiscover/responseschema/2006">
  <Response xmlns="http://schemas.microsoft.com/exchange/autodiscover/outlook/responseschema/2006a">
    <Account>
      <AccountType>email</AccountType>
      <Action>settings</Action>
      <Protocol>
        <Type>IMAP</Type>
        <Server>%[1]s</Server>
        <Port>%[3]d</Port>
        <DomainRequired>off</DomainRequired>
        <LoginName>%[2]s</LoginName>
        <SPA>off</SPA>
        <SSL>on</SSL>
        <AuthRequired>on</AuthRequired>
      </Protocol>
      <Protocol>
        <Type>SMTP</Type>
        <Server>%[1]s</Server>
        <Port>%[4]d</Port>
        <DomainRequired>off</DomainRequired>
        <LoginName>%[2]s</LoginName>
        <SPA>off</SPA>
        <Encryption>SSL</Encryption>
        <AuthRequired>on</AuthRequired>
        <UsePOPAuth>off</UsePOPAuth>
        <SMTPLast>off</SMTPLast>
      </Protocol>
    </Account>
  </Response>
</Autodiscover>
`, host, user, portIMAP, portSubmission)), true
}

// AutoconfigHandler serves mail apps behind Apache (no panel session):
// GET /autoconfig (Thunderbird; the domain from ?emailaddress= or the
// forwarded host) and POST /autodiscover (Outlook). Unknown domains get 404.
func (s *Service) AutoconfigHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /autoconfig", func(w http.ResponseWriter, r *http.Request) {
		domain, ok := emailDomain(r.URL.Query().Get("emailaddress"))
		if !ok {
			host := r.Header.Get("X-Forwarded-Host")
			if i := strings.IndexByte(host, ','); i >= 0 {
				host = host[:i]
			}
			if h, _, found := strings.Cut(host, ":"); found {
				host = h
			}
			domain = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(host)), "autoconfig.")
		}
		out, ok := s.ThunderbirdConfig(r.Context(), domain)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write(out)
	})
	// Apache's ProxyPassMatch appends the request's path to the target.
	autodiscover := func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		out, ok := s.OutlookAutodiscover(r.Context(), body)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write(out)
	}
	mux.HandleFunc("POST /autodiscover", autodiscover)
	mux.HandleFunc("POST /autodiscover/{rest...}", autodiscover)
	return mux
}

// ServeAutoconfig answers mail apps on AutoconfigAddr until ctx ends.
func (s *Service) ServeAutoconfig(ctx context.Context) error {
	srv := &http.Server{Addr: AutoconfigAddr, Handler: s.AutoconfigHandler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 20 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func uuid() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%X-%X-%X-%X-%X", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// MobileConfig is an Apple configuration profile (iPhone, iPad, Mac) that
// sets up one mailbox; the password is asked for on the device.
func (s *Service) MobileConfig(ctx context.Context, p *auth.Principal, mailboxID string) (name string, data []byte, err error) {
	m, err := s.db.MailboxByID(ctx, mailboxID)
	if err != nil {
		return "", nil, err
	}
	d, err := s.db.DomainByID(ctx, m.DomainID)
	if err != nil {
		return "", nil, err
	}
	if _, _, err := s.access(ctx, p, d.AccountID); err != nil {
		return "", nil, err
	}
	email := m.LocalPart + "@" + d.Name
	host := xmlText(s.serverFor(ctx, d.AccountID))
	e := xmlText(email)
	ident := "xcp.mail." + strings.ReplaceAll(strings.ReplaceAll(email, "@", "."), "+", "-")
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>PayloadContent</key>
  <array>
    <dict>
      <key>EmailAccountDescription</key><string>%[1]s</string>
      <key>EmailAccountName</key><string>%[1]s</string>
      <key>EmailAccountType</key><string>EmailTypeIMAP</string>
      <key>EmailAddress</key><string>%[1]s</string>
      <key>IncomingMailServerAuthentication</key><string>EmailAuthPassword</string>
      <key>IncomingMailServerHostName</key><string>%[2]s</string>
      <key>IncomingMailServerPortNumber</key><integer>%[4]d</integer>
      <key>IncomingMailServerUseSSL</key><true/>
      <key>IncomingMailServerUsername</key><string>%[1]s</string>
      <key>OutgoingMailServerAuthentication</key><string>EmailAuthPassword</string>
      <key>OutgoingMailServerHostName</key><string>%[2]s</string>
      <key>OutgoingMailServerPortNumber</key><integer>%[5]d</integer>
      <key>OutgoingMailServerUseSSL</key><true/>
      <key>OutgoingMailServerUsername</key><string>%[1]s</string>
      <key>OutgoingPasswordSameAsIncomingPassword</key><true/>
      <key>PayloadDisplayName</key><string>%[1]s</string>
      <key>PayloadIdentifier</key><string>%[3]s.account</string>
      <key>PayloadType</key><string>com.apple.mail.managed</string>
      <key>PayloadUUID</key><string>%[6]s</string>
      <key>PayloadVersion</key><integer>1</integer>
    </dict>
  </array>
  <key>PayloadDisplayName</key><string>Mail: %[1]s</string>
  <key>PayloadIdentifier</key><string>%[3]s</string>
  <key>PayloadRemovalDisallowed</key><false/>
  <key>PayloadType</key><string>Configuration</string>
  <key>PayloadUUID</key><string>%[7]s</string>
  <key>PayloadVersion</key><integer>1</integer>
</dict>
</plist>
`, e, host, xmlText(ident), portIMAP, portSubmission, uuid(), uuid())
	return strings.ReplaceAll(email, "@", "_at_") + ".mobileconfig", []byte(body), nil
}
