package dnsprovider

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CloudflareBase is the address of Cloudflare's API. It is fixed: the token goes out as a bearer token.
const CloudflareBase = "https://api.cloudflare.com/client/v4"

const (
	cfTimeout  = 25 * time.Second
	cfMaxReply = 4 << 20
)

// Cloudflare is the backend of Cloudflare's DNS.
type Cloudflare struct {
	token string
	base  string
	http  *http.Client
}

// NewCloudflare returns the backend for an API token.
func NewCloudflare(token string) *Cloudflare { return NewCloudflareAt(token, CloudflareBase) }

// NewCloudflareAt points the backend at another address (tests).
func NewCloudflareAt(token, base string) *Cloudflare {
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: cfTimeout,
		DisableKeepAlives:     true,
	}
	return &Cloudflare{token: token, base: strings.TrimSuffix(base, "/"), http: &http.Client{
		Transport: tr, Timeout: cfTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the token never follows an answer elsewhere
	}}
}

type cfEnvelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result     json.RawMessage `json:"result"`
	ResultInfo struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
		TotalCount int `json:"total_count"`
	} `json:"result_info"`
}

type cfRecord struct {
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type"`
	Name     string         `json:"name"`
	Content  string         `json:"content,omitempty"`
	TTL      int            `json:"ttl"`
	Priority *int           `json:"priority,omitempty"`
	Proxied  *bool          `json:"proxied,omitempty"`
	Comment  string         `json:"comment,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

func (c *Cloudflare) do(ctx context.Context, method, path string, query url.Values, body any) (*cfEnvelope, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, &Error{Kind: KindFailed, Detail: "bad request"}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", "XCP-dns/1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address and never the token
		}
		return nil, &Error{Kind: KindUnreachable, Detail: "Cloudflare could not be reached: " + shorten(err.Error())}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, cfMaxReply))
	var env cfEnvelope
	_ = json.Unmarshal(raw, &env)
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &Error{Kind: KindBadToken, Detail: "Cloudflare refused the token" + cfMessage(&env, ": ")}
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &Error{Kind: KindRateLimited, Detail: "Cloudflare asked to slow down"}
	case resp.StatusCode >= 500:
		return nil, &Error{Kind: KindUnreachable, Detail: "Cloudflare answered " + strconv.Itoa(resp.StatusCode)}
	case !env.Success:
		return nil, &Error{Kind: KindFailed, Detail: "Cloudflare said no" + cfMessage(&env, ": ")}
	}
	return &env, nil
}

func cfMessage(e *cfEnvelope, prefix string) string {
	if len(e.Errors) == 0 {
		return ""
	}
	return prefix + shorten(e.Errors[0].Message)
}

func shorten(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Verify checks the token, then that it can read zones.
func (c *Cloudflare) Verify(ctx context.Context) (string, error) {
	env, err := c.do(ctx, http.MethodGet, "/user/tokens/verify", nil, nil)
	if err != nil {
		return "", err
	}
	var r struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(env.Result, &r)
	if r.Status != "" && r.Status != "active" {
		return "", &Error{Kind: KindBadToken, Detail: "the token is " + r.Status}
	}
	z, err := c.do(ctx, http.MethodGet, "/zones", url.Values{"per_page": {"5"}}, nil)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("the token is active and sees %d zone(s)", z.ResultInfo.TotalCount), nil
}

type cfZone struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	NameServers []string `json:"name_servers"`
}

// FindZone looks a zone up by name.
func (c *Cloudflare) FindZone(ctx context.Context, name string) (*RemoteZone, error) {
	env, err := c.do(ctx, http.MethodGet, "/zones", url.Values{"name": {name}}, nil)
	if err != nil {
		return nil, err
	}
	var zs []cfZone
	if err := json.Unmarshal(env.Result, &zs); err != nil {
		return nil, &Error{Kind: KindFailed, Detail: "Cloudflare's answer could not be read"}
	}
	for _, z := range zs {
		if strings.EqualFold(z.Name, name) {
			return &RemoteZone{ID: z.ID, NameServers: z.NameServers}, nil
		}
	}
	return nil, nil
}

// CreateZone adds a zone to an account at Cloudflare.
func (c *Cloudflare) CreateZone(ctx context.Context, name, accountID string) (*RemoteZone, error) {
	env, err := c.do(ctx, http.MethodPost, "/zones", nil, map[string]any{"name": name, "account": map[string]string{"id": accountID}, "type": "full"})
	if err != nil {
		return nil, err
	}
	var z cfZone
	if err := json.Unmarshal(env.Result, &z); err != nil || z.ID == "" {
		return nil, &Error{Kind: KindFailed, Detail: "Cloudflare's answer could not be read"}
	}
	return &RemoteZone{ID: z.ID, NameServers: z.NameServers}, nil
}

func fromCF(r cfRecord) Rec {
	rec := Rec{ID: r.ID, Name: strings.ToLower(r.Name), Type: r.Type, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Data: r.Data, Comment: r.Comment, Proxied: r.Proxied}
	return rec
}

func toCF(r Rec) cfRecord {
	return cfRecord{Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Priority: r.Priority, Data: r.Data, Comment: r.Comment, Proxied: r.Proxied}
}

// List returns every record of a zone.
func (c *Cloudflare) List(ctx context.Context, zoneID string) ([]Rec, error) {
	var out []Rec
	for page := 1; page <= 50; page++ {
		env, err := c.do(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/dns_records", url.Values{"per_page": {"100"}, "page": {strconv.Itoa(page)}}, nil)
		if err != nil {
			return nil, err
		}
		var rs []cfRecord
		if err := json.Unmarshal(env.Result, &rs); err != nil {
			return nil, &Error{Kind: KindFailed, Detail: "Cloudflare's answer could not be read"}
		}
		for _, r := range rs {
			out = append(out, fromCF(r))
		}
		if page >= env.ResultInfo.TotalPages {
			break
		}
	}
	return out, nil
}

// Create adds a record.
func (c *Cloudflare) Create(ctx context.Context, zoneID string, r Rec) error {
	_, err := c.do(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", nil, toCF(r))
	return err
}

// Update replaces a record.
func (c *Cloudflare) Update(ctx context.Context, zoneID, id string, r Rec) error {
	_, err := c.do(ctx, http.MethodPut, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, toCF(r))
	return err
}

// Delete removes a record.
func (c *Cloudflare) Delete(ctx context.Context, zoneID, id string) error {
	_, err := c.do(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), nil, nil)
	return err
}
