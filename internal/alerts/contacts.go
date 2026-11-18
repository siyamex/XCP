package alerts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/siyamex/XCP/internal/apperr"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/validate"
)

// Channels.
const (
	ChannelEmail    = "email"
	ChannelWebhook  = "webhook"
	ChannelSlack    = "slack"
	ChannelDiscord  = "discord"
	ChannelTelegram = "telegram"
)

// Channels are the ways contacts are told.
var Channels = []string{ChannelEmail, ChannelWebhook, ChannelSlack, ChannelDiscord, ChannelTelegram}

// MaxContacts bounds the contacts.
const MaxContacts = 50

// Notification events.
const (
	EventOpened   = "opened"
	EventWorse    = "worse" // a warning became critical
	EventResolved = "resolved"
	EventTest     = "test"
)

// target is a contact's sealed destination.
type target struct {
	To     string `json:"to,omitempty"`     // email
	URL    string `json:"url,omitempty"`    // webhook, Slack, Discord
	Secret string `json:"secret,omitempty"` // webhook: HMAC key of X-XCP-Signature
	Token  string `json:"token,omitempty"`  // Telegram bot token
	Chat   string `json:"chat,omitempty"`   // Telegram chat
}

// ContactInput is a new or changed contact. The target fields may be empty
// on a change to keep the stored ones (the panel never shows them again).
type ContactInput struct {
	Name    string   `json:"name"`
	Channel string   `json:"channel"`
	To      string   `json:"to"`
	URL     string   `json:"url"`
	Secret  string   `json:"secret"`
	Token   string   `json:"token"`
	Chat    string   `json:"chat"`
	Kinds   []string `json:"kinds"` // empty: all
	Enabled bool     `json:"enabled"`
}

// Contact is a contact as the panel shows it: the target only as a hint.
type Contact struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Channel string    `json:"channel"`
	Hint    string    `json:"hint"`
	Kinds   []string  `json:"kinds"`
	Enabled bool      `json:"enabled"`
	Created time.Time `json:"created_at"`
}

func contactView(c store.AlertContact) Contact {
	return Contact{ID: c.ID, Name: c.Name, Channel: c.Channel, Hint: c.Hint, Kinds: c.Kinds, Enabled: c.Enabled, Created: c.CreatedAt}
}

var (
	telegramToken = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{30,64}$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{4,31})$`)
)

// checkTarget validates the channel's destination and returns its hint.
func checkTarget(channel string, t target) (string, error) {
	switch channel {
	case ChannelEmail:
		a, err := mail.ParseAddress(t.To)
		if err != nil || a.Address != t.To || !strings.Contains(t.To, "@") {
			return "", badField("to", validate.CodeFormat, "not an email address")
		}
		return t.To, nil
	case ChannelWebhook, ChannelSlack, ChannelDiscord:
		u, err := url.Parse(t.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(t.URL) > 2000 {
			return "", badField("url", validate.CodeFormat, "an https:// address")
		}
		host := strings.ToLower(u.Hostname())
		switch {
		case channel == ChannelSlack && host != "hooks.slack.com":
			return "", badField("url", validate.CodeFormat, "a Slack incoming webhook (https://hooks.slack.com/...)")
		case channel == ChannelDiscord && (host != "discord.com" && host != "discordapp.com" || !strings.HasPrefix(u.Path, "/api/webhooks/")):
			return "", badField("url", validate.CodeFormat, "a Discord webhook (https://discord.com/api/webhooks/...)")
		}
		if channel == ChannelWebhook && len(t.Secret) > 200 {
			return "", badField("secret", validate.CodeTooLong, "at most 200 characters")
		}
		return "https://" + u.Host + "/…", nil
	case ChannelTelegram:
		if !telegramToken.MatchString(t.Token) {
			return "", badField("token", validate.CodeFormat, "a bot token from @BotFather, like 123456:ABC...")
		}
		if !telegramChat.MatchString(t.Chat) {
			return "", badField("chat", validate.CodeFormat, "a chat ID (a number) or @channelname")
		}
		return "chat " + t.Chat, nil
	}
	return "", badField("channel", validate.CodeFormat, "one of "+strings.Join(Channels, ", "))
}

func (s *Service) seal(id string, t target) []byte {
	b, _ := json.Marshal(t) //nolint:gosec // G117: sealed right here, never sent
	return s.box.Seal(b, []byte("alert-contact:"+id))
}

func (s *Service) open(c *store.AlertContact) (target, error) {
	var t target
	b, err := s.box.Open(c.TargetEnc, []byte("alert-contact:"+c.ID))
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(b, &t)
}

// Contacts lists the contacts.
func (s *Service) Contacts(ctx context.Context, p *auth.Principal) ([]Contact, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	cs, err := store.ListAlertContacts(ctx, s.db.R)
	if err != nil {
		return nil, err
	}
	out := make([]Contact, 0, len(cs))
	for _, c := range cs {
		out = append(out, contactView(c))
	}
	return out, nil
}

// SaveContact adds a contact (id "") or changes one.
func (s *Service) SaveContact(ctx context.Context, c auth.Client, p *auth.Principal, id string, in ContactInput) (Contact, error) {
	if err := admin(p); err != nil {
		return Contact{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 100 {
		return Contact{}, badField("name", validate.CodeRequired, "a name of at most 100 characters")
	}
	kinds := []string{}
	for _, k := range in.Kinds {
		if !slices.Contains(Kinds, k) {
			return Contact{}, badField("kinds", validate.CodeFormat, "unknown alert kind "+k)
		}
		if !slices.Contains(kinds, k) {
			kinds = append(kinds, k)
		}
	}
	t := target{To: strings.TrimSpace(in.To), URL: strings.TrimSpace(in.URL), Secret: in.Secret, Token: strings.TrimSpace(in.Token), Chat: strings.TrimSpace(in.Chat)}
	ct := store.AlertContact{ID: id, Name: in.Name, Channel: in.Channel, Kinds: kinds, Enabled: in.Enabled, CreatedAt: s.Now().UTC()}
	keep := false
	if id != "" {
		old, err := store.AlertContactByID(ctx, s.db.R, id)
		if err != nil {
			return Contact{}, err
		}
		ct.CreatedAt = old.CreatedAt
		if t == (target{}) && old.Channel == in.Channel {
			keep = true
			ct.TargetEnc, ct.Hint = old.TargetEnc, old.Hint
		}
	} else {
		cs, err := store.ListAlertContacts(ctx, s.db.R)
		if err != nil {
			return Contact{}, err
		}
		if len(cs) >= MaxContacts {
			return Contact{}, apperr.NewConflict("too_many", fmt.Sprintf("at most %d contacts", MaxContacts))
		}
		ct.ID = ids.New()
	}
	if !keep {
		hint, err := checkTarget(in.Channel, t)
		if err != nil {
			return Contact{}, err
		}
		ct.Hint, ct.TargetEnc = hint, s.seal(ct.ID, t)
	}
	action := "alerts.contact_add"
	if id != "" {
		action = "alerts.contact_change"
	}
	err := s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.PutAlertContact(ctx, tx, &ct); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, action, "alert_contact", ct.ID, map[string]any{
			"name": ct.Name, "channel": ct.Channel, "target": ct.Hint, "kinds": ct.Kinds, "enabled": ct.Enabled,
		}))
	})
	return contactView(ct), err
}

// DeleteContact removes a contact.
func (s *Service) DeleteContact(ctx context.Context, c auth.Client, p *auth.Principal, id string) error {
	if err := admin(p); err != nil {
		return err
	}
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.DeleteAlertContact(ctx, tx, id); err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, event(c, p, "alerts.contact_remove", "alert_contact", id, nil))
	})
}

// TestContact queues a test message to one contact; the job's result says
// whether it went out.
func (s *Service) TestContact(ctx context.Context, p *auth.Principal, id string) (string, error) {
	if err := admin(p); err != nil {
		return "", err
	}
	if _, err := store.AlertContactByID(ctx, s.db.R, id); err != nil {
		return "", err
	}
	return s.jobs.Enqueue(ctx, JobNotify, notifyPayload{ContactID: id, Event: EventTest}, jobs.EnqueueOptions{MaxAttempts: 1, CreatedBy: p.Login.ID})
}

type notifyPayload struct {
	ContactID string `json:"contact_id"`
	AlertID   string `json:"alert_id,omitempty"`
	Event     string `json:"event"`
}

// enqueueNotes queues, inside tx, one message per enabled contact that
// wants the alert's kind.
func (s *Service) enqueueNotes(ctx context.Context, tx *sql.Tx, alertID, ev string) error {
	a, err := store.AlertByID(ctx, tx, alertID)
	if err != nil {
		return err
	}
	cs, err := store.ListAlertContacts(ctx, tx)
	if err != nil {
		return err
	}
	for _, c := range cs {
		if !c.Enabled || len(c.Kinds) > 0 && !slices.Contains(c.Kinds, a.Kind) {
			continue
		}
		if _, err := s.jobs.EnqueueTx(ctx, tx, JobNotify, notifyPayload{ContactID: c.ID, AlertID: a.ID, Event: ev}, jobs.EnqueueOptions{
			LockKey: "alert-contact:" + c.ID, MaxAttempts: 5, CreatedBy: "alerts",
		}); err != nil {
			return err
		}
	}
	return nil
}

// message is one notification.
type message struct {
	Event    string     `json:"event"`
	Kind     string     `json:"kind"`
	Key      string     `json:"key"`
	Severity string     `json:"severity"`
	Subject  string     `json:"subject"`
	Detail   string     `json:"detail"`
	Server   string     `json:"server"`
	URL      string     `json:"url"`
	OpenedAt time.Time  `json:"opened_at"`
	Resolved *time.Time `json:"resolved_at"`
}

// title is the message's first line.
func (m message) title() string {
	label := map[string]string{EventResolved: "Resolved", EventTest: "Test"}[m.Event]
	if label == "" {
		label = map[string]string{Critical: "CRITICAL", Warning: "Warning"}[m.Severity]
	}
	return fmt.Sprintf("[%s] %s: %s", m.Server, label, m.Subject)
}

func (m message) text() string {
	var b strings.Builder
	b.WriteString(m.Detail + "\n\n")
	if m.Event != EventTest {
		b.WriteString("Since: " + m.OpenedAt.UTC().Format("2006-01-02 15:04 UTC") + "\n")
	}
	if m.Resolved != nil {
		b.WriteString("Resolved: " + m.Resolved.UTC().Format("2006-01-02 15:04 UTC") + "\n")
	}
	b.WriteString(m.URL + "\n")
	return b.String()
}

func (s *Service) notifyJob(ctx context.Context, j *jobs.Job, _ jobs.Reporter) (any, error) {
	var pl notifyPayload
	if err := json.Unmarshal(j.Payload, &pl); err != nil {
		return nil, err
	}
	c, err := store.AlertContactByID(ctx, s.db.R, pl.ContactID)
	if errors.Is(err, store.ErrNotFound) {
		return map[string]string{"skipped": "the contact was removed"}, nil
	}
	if err != nil {
		return nil, err
	}
	m := message{Event: pl.Event, Server: s.info.Hostname(ctx), URL: s.info.PanelURL(ctx) + "/alerts"}
	if pl.Event == EventTest {
		m.Kind, m.Severity, m.Subject = "test", Warning, "test message"
		m.Detail = "This is a test of the alert contact \"" + c.Name + "\". Alerts about this server will arrive like this."
	} else {
		a, err := store.AlertByID(ctx, s.db.R, pl.AlertID)
		if errors.Is(err, store.ErrNotFound) {
			return map[string]string{"skipped": "the alert is gone"}, nil
		}
		if err != nil {
			return nil, err
		}
		m.Kind, m.Key, m.Severity, m.Subject, m.Detail, m.OpenedAt, m.Resolved = a.Kind, a.Key, a.Severity, a.Subject, a.Detail, a.OpenedAt, a.ResolvedAt
	}
	t, err := s.open(c)
	if err != nil {
		return nil, fmt.Errorf("the contact's destination cannot be read: %w", err)
	}
	if err := s.send(ctx, c.Channel, t, m); err != nil {
		return nil, err
	}
	return map[string]string{"sent": c.Channel + " " + c.Hint}, nil
}

func (s *Service) send(ctx context.Context, channel string, t target, m message) error {
	switch channel {
	case ChannelEmail:
		return s.mailer.Send(ctx, s.info.From(ctx), t.To, m.title(), m.text())
	case ChannelWebhook:
		body, _ := json.Marshal(m)
		h := map[string]string{"Content-Type": "application/json", "X-XCP-Event": m.Event}
		if t.Secret != "" {
			mac := hmac.New(sha256.New, []byte(t.Secret))
			mac.Write(body)
			h["X-XCP-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return s.post(ctx, t.URL, body, h)
	case ChannelSlack:
		body, _ := json.Marshal(map[string]string{"text": "*" + m.title() + "*\n" + m.text()})
		return s.post(ctx, t.URL, body, map[string]string{"Content-Type": "application/json"})
	case ChannelDiscord:
		text := "**" + m.title() + "**\n" + m.text()
		if len(text) > 1900 {
			text = text[:1900] + "…"
		}
		body, _ := json.Marshal(map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}})
		return s.post(ctx, t.URL, body, map[string]string{"Content-Type": "application/json"})
	case ChannelTelegram:
		text := m.title() + "\n\n" + m.text()
		if len(text) > 4000 {
			text = text[:4000] + "…"
		}
		body, _ := json.Marshal(map[string]any{"chat_id": t.Chat, "text": text, "disable_web_page_preview": true})
		// The token is in the path; errors must not repeat it.
		err := s.post(ctx, s.TelegramAPI+"/bot"+t.Token+"/sendMessage", body, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return errors.New(strings.ReplaceAll(err.Error(), t.Token, "<token>"))
		}
		return nil
	}
	return fmt.Errorf("unknown channel %q", channel)
}

func (s *Service) post(ctx context.Context, u string, body []byte, h map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "XCP-alerts")
	resp, err := s.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("sending failed: %w", ue.Err) // without the URL, which may hold a secret
		}
		return err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the receiver answered %s: %s", resp.Status, strings.TrimSpace(string(answer)))
	}
	return nil
}
