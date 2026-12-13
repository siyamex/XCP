// Package mofh connects the panel to a MyOwnFreeHost reseller account (ADR-0104).
// MyOwnFreeHost (iFastNet) is a free hosting service; its reseller API makes, suspends,
// removes and changes vPanel accounts. The API answers 200 for everything, so every
// reply is read for the error the body carries.
package mofh

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The API's addresses. The host is fixed: the credentials go out as basic auth, so the
// address must not be something an admin (or a bug) can point elsewhere.
const (
	DefaultBase  = "https://panel.myownfreehost.net/json-api/"
	FallbackBase = "https://panel.myownfreehost.net:2087/json-api/"
	maxReply     = 1 << 20
	callTimeout  = 25 * time.Second
)

// Kinds of failure.
const (
	KindUnreachable  = "unreachable"     // nothing answered
	KindTLS          = "tls"             // the certificate did not verify
	KindIPNotAllowed = "ip_not_allowed"  // the host does not accept calls from this server's address
	KindBadLogin     = "bad_credentials" // the API user or password is wrong
	KindFailed       = "failed"          // the host answered that it did not do it
)

// Error is a failed call.
type Error struct {
	Kind   string
	Detail string
	SeenIP string // the address the host saw, when it said
}

func (e *Error) Error() string { return e.Detail }

// Creds are the API login.
type Creds struct {
	User, Pass  string
	InsecureTLS bool // skip the certificate check (the host's certificate lapses now and then)
}

// Client calls the API.
type Client struct {
	base, fallback string
}

// NewClient returns a client of the real API.
func NewClient() *Client { return &Client{base: DefaultBase, fallback: FallbackBase} }

func (c *Client) httpClient(insecure bool) *http.Client {
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: callTimeout,
		DisableKeepAlives:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}, //nolint:gosec // a switch the admin sets, shown with a warning
	}
	return &http.Client{
		Transport: tr, Timeout: callTimeout,
		// The login is basic auth: never follow an answer to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var seenIPRe = regexp.MustCompile(`calling \(([0-9a-fA-F:.]+)\)`)

// classify turns the error text of an API answer into a kind.
func classify(msg string) *Error {
	m := strings.ToLower(msg)
	e := &Error{Kind: KindFailed, Detail: strings.Join(strings.Fields(msg), " ")}
	if len(e.Detail) > 300 {
		e.Detail = e.Detail[:300]
	}
	switch {
	case strings.Contains(m, "does not match the allowed ip"):
		e.Kind = KindIPNotAllowed
		if g := seenIPRe.FindStringSubmatch(msg); g != nil {
			e.SeenIP = g[1]
		}
		e.Detail = "this server's address is not in the allowed IP list of the reseller account"
	case strings.Contains(m, "appears to be invalid"):
		// The host gives this answer for a wrong login, and also for a call from an address that is not allowed.
		e.Kind = KindBadLogin
		e.Detail = "the API user or password was refused (or this server's address is not in the allowed IP list)"
	}
	return e
}

// Reply is a decoded answer.
type Reply struct {
	Body any
	Raw  string
}

// Call posts form (or gets, with a nil form and method GET) to script and returns the decoded answer.
// An error carried by the body is returned as *Error.
func (c *Client) Call(ctx context.Context, cr Creds, method, script string, form url.Values) (*Reply, error) {
	rep, err := c.once(ctx, cr, c.base, method, script, form)
	var ce *Error
	if errors.As(err, &ce) && (ce.Kind == KindUnreachable) && c.fallback != "" {
		if r2, err2 := c.once(ctx, cr, c.fallback, method, script, form); err2 == nil || !isKind(err2, KindUnreachable) {
			return r2, err2
		}
	}
	return rep, err
}

func isKind(err error, kind string) bool {
	var ce *Error
	return errors.As(err, &ce) && ce.Kind == kind
}

func (c *Client) once(ctx context.Context, cr Creds, base, method, script string, form url.Values) (*Reply, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode()) // the body, not the address: it carries passwords
	}
	req, err := http.NewRequestWithContext(ctx, method, base+script, body)
	if err != nil {
		return nil, &Error{Kind: KindFailed, Detail: "bad request"}
	}
	if cr.User != "" {
		req.SetBasicAuth(cr.User, cr.Pass)
	}
	req.Header.Set("User-Agent", "XCP-mofh/1")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := c.httpClient(cr.InsecureTLS).Do(req)
	if err != nil {
		return nil, transportError(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return nil, &Error{Kind: KindUnreachable, Detail: "the answer was cut off"}
	}
	text := strings.TrimSpace(string(raw))
	rep := &Reply{Raw: text}
	if err := json.Unmarshal(raw, &rep.Body); err != nil {
		// The domain calls answer with a bare number or null: keep the text.
		rep.Body = nil
	}
	if m, ok := rep.Body.(map[string]any); ok {
		if cp, ok := m["cpanelresult"].(map[string]any); ok {
			if msg, _ := cp["error"].(string); msg != "" {
				return rep, classify(msg)
			}
			if d, ok := cp["data"].(map[string]any); ok && fmt.Sprint(d["result"]) == "0" {
				reason, _ := d["reason"].(string)
				return rep, classify(reason)
			}
		}
	}
	if resp.StatusCode >= 500 {
		return rep, &Error{Kind: KindUnreachable, Detail: fmt.Sprintf("the host answered %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return rep, &Error{Kind: KindFailed, Detail: fmt.Sprintf("the host answered %d", resp.StatusCode)}
	}
	return rep, nil
}

func transportError(err error) *Error {
	var cv *tls.CertificateVerificationError
	switch {
	case errors.As(err, &cv) || strings.Contains(err.Error(), "x509:"):
		return &Error{Kind: KindTLS, Detail: "the host's certificate did not verify; if it has lapsed, the check can be skipped for this connection"}
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "deadline"):
		return &Error{Kind: KindUnreachable, Detail: "the host did not answer in time"}
	}
	return &Error{Kind: KindUnreachable, Detail: "the host could not be reached"}
}

// succeeded reports whether an answer has a status of 1 somewhere in it
// ({"result":[{"status":1}]}, {"passwd":[{"status":1}]}, ...) and says what it said.
func succeeded(body any) (ok bool, msg string) {
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if st, has := x["status"]; has && fmt.Sprint(st) == "1" {
				ok = true
			} else if has && msg == "" {
				msg, _ = x["statusmsg"].(string)
			}
			for k, c := range x {
				if k != "status" {
					walk(c)
				}
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(body)
	if msg == "" {
		msg = "the host did not accept it"
	}
	return ok, msg
}

// find returns the first string value stored under key anywhere in the answer.
func find(body any, key string) string {
	switch x := body.(type) {
	case map[string]any:
		if s, ok := x[key].(string); ok && s != "" {
			return s
		}
		for _, c := range x {
			if s := find(c, key); s != "" {
				return s
			}
		}
	case []any:
		for _, c := range x {
			if s := find(c, key); s != "" {
				return s
			}
		}
	}
	return ""
}

// packages lists the package names in an answer ({"package":[{"name":"Default"}, ...]}).
func packages(body any) []string {
	out := []string{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if p, ok := x["package"].([]any); ok {
				for _, e := range p {
					if m, ok := e.(map[string]any); ok {
						if n, _ := m["name"].(string); n != "" {
							out = append(out, n)
						}
					}
				}
				return
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(body)
	return out
}
