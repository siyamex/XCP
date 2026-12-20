package lists

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/store"
)

// Defaults of the connection to Mailman's REST API (set up by xcp-install).
const (
	DefaultAPI        = "http://127.0.0.1:8001/3.1"
	DefaultSecretFile = "/etc/xcp/secrets/mailman-rest" //nolint:gosec // G101: a file path, not a credential
)

// ErrUnavailable means Mailman is not installed or not answering.
var ErrUnavailable = errors.New("mailing lists are not available on this server")

// apiError is Mailman's refusal.
type apiError struct {
	Status int
	Text   string
}

func (e *apiError) Error() string { return fmt.Sprintf("Mailman answered %d: %s", e.Status, e.Text) }

// Mailman is a client of Mailman 3's REST API, on this server only.
type Mailman struct {
	Base       string
	SecretFile string
	HTTP       *http.Client
	node       string // set: the Mailman of that node, through its agent, which signs in itself (ADR-0164)
	mu         sync.Mutex
	user, pass string
	read       time.Time
}

// NewMailman returns a client with the defaults.
func NewMailman() *Mailman {
	return &Mailman{Base: DefaultAPI, SecretFile: DefaultSecretFile, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

func (m *Mailman) login() (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pass != "" && time.Since(m.read) < time.Minute {
		return m.user, m.pass, nil
	}
	b, err := os.ReadFile(m.SecretFile)
	if err != nil {
		return "", "", errors.Join(ErrUnavailable, err)
	}
	u, p, ok := strings.Cut(strings.TrimSpace(string(b)), ":")
	if !ok || u == "" || p == "" {
		return "", "", fmt.Errorf("%w: the REST login is not set", ErrUnavailable)
	}
	m.user, m.pass, m.read = u, p, time.Now()
	return u, p, nil
}

// do sends a request; form is sent as a form body. A 2xx answer's JSON goes in out (when not nil). A 404 is ErrNotFound-like: Status 404.
func (m *Mailman) do(ctx context.Context, method, path string, form url.Values, out any) error {
	var user, pass string
	if m.node == "" {
		var err error
		if user, pass, err = m.login(); err != nil {
			return err
		}
	} else {
		ctx = store.WithNode(ctx, m.node)
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, m.Base+path, body)
	if err != nil {
		return err
	}
	if m.node == "" {
		req.SetBasicAuth(user, pass)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := m.HTTP.Do(req)
	if err != nil {
		return errors.Join(ErrUnavailable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		m.mu.Lock()
		m.pass = "" // read the file again next time
		m.mu.Unlock()
		return fmt.Errorf("%w: Mailman refused the panel's login", ErrUnavailable)
	}
	if resp.StatusCode >= 300 {
		text := strings.TrimSpace(string(raw))
		var j struct {
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(raw, &j) == nil && j.Description != "" {
			text = j.Description
		}
		return &apiError{Status: resp.StatusCode, Text: text}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func notFound(err error) bool {
	var a *apiError
	return errors.As(err, &a) && a.Status == http.StatusNotFound
}

// Ping tells whether Mailman answers.
func (m *Mailman) Ping(ctx context.Context) error {
	return m.do(ctx, http.MethodGet, "/system", nil, nil)
}

// EnsureDomain makes Mailman know a mail host.
func (m *Mailman) EnsureDomain(ctx context.Context, host string) error {
	err := m.do(ctx, http.MethodGet, "/domains/"+url.PathEscape(host), nil, nil)
	if err == nil {
		return nil
	}
	if !notFound(err) {
		return err
	}
	return m.do(ctx, http.MethodPost, "/domains", url.Values{"mail_host": {host}}, nil)
}

// DeleteDomain removes a mail host (it must have no lists); one that is not there is fine.
func (m *Mailman) DeleteDomain(ctx context.Context, host string) error {
	err := m.do(ctx, http.MethodDelete, "/domains/"+url.PathEscape(host), nil, nil)
	if notFound(err) {
		return nil
	}
	return err
}

// CreateList makes a list with an owner.
func (m *Mailman) CreateList(ctx context.Context, fqdn, owner string) error {
	if err := m.do(ctx, http.MethodPost, "/lists", url.Values{"fqdn_listname": {fqdn}, "style_name": {"legacy-default"}}, nil); err != nil {
		return err
	}
	return m.do(ctx, http.MethodPost, "/members", url.Values{
		"list_id": {listID(fqdn)}, "subscriber": {owner}, "role": {"owner"}, "pre_verified": {"true"}, "pre_confirmed": {"true"},
	}, nil)
}

// DeleteList removes a list; one that is not there is fine.
func (m *Mailman) DeleteList(ctx context.Context, fqdn string) error {
	err := m.do(ctx, http.MethodDelete, "/lists/"+url.PathEscape(fqdn), nil, nil)
	if notFound(err) {
		return nil
	}
	return err
}

// listID is Mailman's id of a list: the address with the @ as a dot.
func listID(fqdn string) string { return strings.Replace(fqdn, "@", ".", 1) }

// Config is the settings of a list the panel shows and changes.
type Config struct {
	Description        string `json:"description"`
	SubscriptionPolicy string `json:"subscription_policy"`
	NonmemberAction    string `json:"default_nonmember_action"`
	MemberAction       string `json:"default_member_action"`
	ArchivePolicy      string `json:"archive_policy"` // never, private or public (ADR-0158)
	MemberCount        int    `json:"-"`
}

// GetConfig reads a list's settings.
func (m *Mailman) GetConfig(ctx context.Context, fqdn string) (*Config, error) {
	var c Config
	if err := m.do(ctx, http.MethodGet, "/lists/"+url.PathEscape(fqdn)+"/config", nil, &c); err != nil {
		return nil, err
	}
	var l struct {
		MemberCount int `json:"member_count"`
	}
	if err := m.do(ctx, http.MethodGet, "/lists/"+url.PathEscape(fqdn), nil, &l); err != nil {
		return nil, err
	}
	c.MemberCount = l.MemberCount
	return &c, nil
}

// PatchConfig changes some of a list's settings.
func (m *Mailman) PatchConfig(ctx context.Context, fqdn string, form url.Values) error {
	return m.do(ctx, http.MethodPatch, "/lists/"+url.PathEscape(fqdn)+"/config", form, nil)
}

// Member is a subscriber or an owner.
type Member struct {
	Email string `json:"email"`
	Name  string `json:"display_name"`
}

// Roster lists the members of a role (member or owner), up to limit.
func (m *Mailman) Roster(ctx context.Context, fqdn, role string, limit int) ([]Member, int, error) {
	var r struct {
		Entries []struct {
			Email   string `json:"email"`
			Display string `json:"display_name"`
		} `json:"entries"`
		Total int `json:"total_size"`
	}
	q := "/roster/" + role + "?count=" + strconv.Itoa(limit) + "&page=1" // Mailman answers 500 to a count without a page
	if err := m.do(ctx, http.MethodGet, "/lists/"+url.PathEscape(fqdn)+q, nil, &r); err != nil {
		return nil, 0, err
	}
	out := make([]Member, 0, len(r.Entries))
	for _, e := range r.Entries {
		out = append(out, Member{Email: e.Email, Name: e.Display})
	}
	return out, r.Total, nil
}

// AddMember subscribes an address with no confirmation (the list owner's own action).
func (m *Mailman) AddMember(ctx context.Context, fqdn, email, name string) error {
	return m.do(ctx, http.MethodPost, "/members", url.Values{
		"list_id": {listID(fqdn)}, "subscriber": {email}, "display_name": {name}, "pre_verified": {"true"}, "pre_confirmed": {"true"}, "pre_approved": {"true"},
	}, nil)
}

// RemoveMember unsubscribes an address; one that is not subscribed is a 404.
func (m *Mailman) RemoveMember(ctx context.Context, fqdn, email string) error {
	return m.do(ctx, http.MethodDelete, "/lists/"+url.PathEscape(fqdn)+"/member/"+url.PathEscape(email), nil, nil)
}

// NodeMailman is the Mailman of a node, reached through the node's agent (the tunnel's Mailman target, ADR-0164); username is the account the calls are
// for, which the router does not need but the agent logs.
func NodeMailman(ag agentrpc.Client, nodeID, username string) *Mailman {
	return &Mailman{
		Base: "http://mailman/3.1",
		HTTP: &http.Client{Timeout: 20 * time.Second, Transport: &agentrpc.TunnelTransport{Agent: ag, Username: username, Target: agentrpc.TunnelMailman}},
		node: nodeID,
	}
}

// AddOwner makes an address an owner of a list.
func (m *Mailman) AddOwner(ctx context.Context, fqdn, owner string) error {
	return m.do(ctx, http.MethodPost, "/members", url.Values{
		"list_id": {listID(fqdn)}, "subscriber": {owner}, "role": {"owner"}, "pre_verified": {"true"}, "pre_confirmed": {"true"},
	}, nil)
}
