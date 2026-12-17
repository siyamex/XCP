package dnsprovider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// KindRoute53 is Amazon Route 53. Its token is "ACCESSKEYID:SECRETKEY" of an IAM user that may change hosted zones.
const KindRoute53 = "route53"

// Route53Base is the address of the Route 53 API. It is fixed: the key signs the request, but is never sent elsewhere.
const Route53Base = "https://route53.amazonaws.com"

// managedID marks the record sets the panel made. Route 53 has no comment on a record, so the panel's records are made as weighted record sets with this set
// identifier (a weighted set with one member answers like a plain one). A plain record set the zone already has is never touched: the panel's record of the same
// name and type is refused with an error that says so.
const managedID = "xcp-managed"

const (
	r53Region  = "us-east-1"
	r53Service = "route53"
	r53Path    = "/2013-04-01/"
	r53NS      = "https://route53.amazonaws.com/doc/2013-04-01/"
)

// Route53 is the backend of Amazon Route 53.
type Route53 struct {
	access, secret string
	base           string
	http           *http.Client
	now            func() time.Time
}

// NewRoute53 returns the backend for a token "ACCESSKEYID:SECRETKEY".
func NewRoute53(token string) *Route53 { return NewRoute53At(token, Route53Base) }

// NewRoute53At points the backend at another address (tests).
func NewRoute53At(token, base string) *Route53 {
	a, s, _ := strings.Cut(token, ":")
	return &Route53{access: a, secret: s, base: strings.TrimSuffix(base, "/"), now: time.Now, http: &http.Client{
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// sigV4 signs a request (AWS Signature Version 4): the headers to add.
func sigV4(access, secret, region, service, method string, u *url.URL, payload []byte, at time.Time) http.Header {
	amz := at.UTC().Format("20060102T150405Z")
	day := amz[:8]
	h := sha256.Sum256(payload)
	canonQuery := strings.ReplaceAll(u.Query().Encode(), "+", "%20")
	canon := strings.Join([]string{method, u.EscapedPath(), canonQuery, "host:" + u.Host + "\nx-amz-date:" + amz + "\n", "host;x-amz-date", hex.EncodeToString(h[:])}, "\n")
	scope := day + "/" + region + "/" + service + "/aws4_request"
	ch := sha256.Sum256([]byte(canon))
	toSign := "AWS4-HMAC-SHA256\n" + amz + "\n" + scope + "\n" + hex.EncodeToString(ch[:])
	mac := func(key []byte, s string) []byte {
		m := hmac.New(sha256.New, key)
		m.Write([]byte(s))
		return m.Sum(nil)
	}
	k := mac(mac(mac(mac([]byte("AWS4"+secret), day), region), service), "aws4_request")
	out := http.Header{}
	out.Set("X-Amz-Date", amz)
	out.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+access+"/"+scope+", SignedHeaders=host;x-amz-date, Signature="+hex.EncodeToString(mac(k, toSign)))
	return out
}

type r53Error struct {
	Error struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Error"`
}

func (c *Route53) do(ctx context.Context, method, path string, query url.Values, body []byte) ([]byte, error) {
	u, err := url.Parse(c.base + r53Path + path)
	if err != nil {
		return nil, err
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range sigV4(c.access, c.secret, r53Region, r53Service, method, u, body, c.now()) {
		req.Header[k] = v
	}
	if body != nil {
		req.Header.Set("Content-Type", "text/xml")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, &Error{Kind: KindUnreachable, Detail: "Route 53 cannot be reached: " + err.Error()}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode/100 == 2 {
		return raw, nil
	}
	var e r53Error
	_ = xml.Unmarshal(raw, &e)
	detail := strings.TrimSpace(e.Error.Code + ": " + e.Error.Message)
	if detail == ":" || detail == "" {
		detail = res.Status
	}
	switch {
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized:
		return nil, &Error{Kind: KindBadToken, Detail: "Route 53 refused the key: " + detail}
	case res.StatusCode == http.StatusBadRequest && e.Error.Code == "Throttling", res.StatusCode == http.StatusTooManyRequests:
		return nil, &Error{Kind: KindRateLimited, Detail: "Route 53 is busy: " + detail}
	}
	return nil, &Error{Kind: KindFailed, Detail: "Route 53: " + detail}
}

type r53Zone struct {
	ID     string `xml:"Id"`
	Name   string `xml:"Name"`
	Config struct {
		Private bool `xml:"PrivateZone"`
	} `xml:"Config"`
}

type r53Delegation struct {
	NameServers []string `xml:"NameServers>NameServer"`
}

func zoneID(id string) string { return strings.TrimPrefix(id, "/hostedzone/") }

// Verify checks the key by asking for one hosted zone.
func (c *Route53) Verify(ctx context.Context) (string, error) {
	if c.access == "" || c.secret == "" {
		return "", &Error{Kind: KindBadToken, Detail: "the key is ACCESSKEYID:SECRETKEY"}
	}
	raw, err := c.do(ctx, http.MethodGet, "hostedzone", url.Values{"maxitems": {"1"}}, nil)
	if err != nil {
		return "", err
	}
	var r struct {
		Zones []r53Zone `xml:"HostedZones>HostedZone"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil {
		return "", &Error{Kind: KindFailed, Detail: "Route 53 answered something unreadable"}
	}
	return "the key works", nil
}

// FindZone returns the public hosted zone of that name.
func (c *Route53) FindZone(ctx context.Context, name string) (*RemoteZone, error) {
	raw, err := c.do(ctx, http.MethodGet, "hostedzonesbyname", url.Values{"dnsname": {host(name) + "."}, "maxitems": {"10"}}, nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		Zones []r53Zone `xml:"HostedZones>HostedZone"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil {
		return nil, &Error{Kind: KindFailed, Detail: "Route 53 answered something unreadable"}
	}
	for _, z := range r.Zones {
		if host(z.Name) == host(name) && !z.Config.Private {
			return c.zone(ctx, zoneID(z.ID))
		}
	}
	return nil, nil
}

func (c *Route53) zone(ctx context.Context, id string) (*RemoteZone, error) {
	raw, err := c.do(ctx, http.MethodGet, "hostedzone/"+id, nil, nil)
	if err != nil {
		return nil, err
	}
	var r struct {
		D r53Delegation `xml:"DelegationSet"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil {
		return nil, &Error{Kind: KindFailed, Detail: "Route 53 answered something unreadable"}
	}
	return &RemoteZone{ID: id, NameServers: r.D.NameServers}, nil
}

// CreateZone makes a public hosted zone (the account id is not used by Route 53).
func (c *Route53) CreateZone(ctx context.Context, name, _ string) (*RemoteZone, error) {
	body := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><CreateHostedZoneRequest xmlns=%q><Name>%s.</Name><CallerReference>xcp-%s-%d</CallerReference></CreateHostedZoneRequest>`,
		r53NS, xmlEscape(host(name)), xmlEscape(host(name)), c.now().UnixNano())
	raw, err := c.do(ctx, http.MethodPost, "hostedzone", nil, []byte(body))
	if err != nil {
		return nil, err
	}
	var r struct {
		Z r53Zone       `xml:"HostedZone"`
		D r53Delegation `xml:"DelegationSet"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil || r.Z.ID == "" {
		return nil, &Error{Kind: KindFailed, Detail: "Route 53 answered something unreadable"}
	}
	return &RemoteZone{ID: zoneID(r.Z.ID), NameServers: r.D.NameServers}, nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

type r53Set struct {
	Name          string   `xml:"Name"`
	Type          string   `xml:"Type"`
	SetIdentifier string   `xml:"SetIdentifier"`
	TTL           int      `xml:"TTL"`
	Values        []string `xml:"ResourceRecords>ResourceRecord>Value"`
}

// sets reads every record set of the zone.
func (c *Route53) sets(ctx context.Context, zone string) ([]r53Set, error) {
	var out []r53Set
	q := url.Values{"maxitems": {"300"}}
	for range 200 {
		raw, err := c.do(ctx, http.MethodGet, "hostedzone/"+zone+"/rrset", q, nil)
		if err != nil {
			return nil, err
		}
		var r struct {
			Sets       []r53Set `xml:"ResourceRecordSets>ResourceRecordSet"`
			Truncated  bool     `xml:"IsTruncated"`
			NextName   string   `xml:"NextRecordName"`
			NextType   string   `xml:"NextRecordType"`
			NextSetIdf string   `xml:"NextRecordIdentifier"`
		}
		if err := xml.Unmarshal(raw, &r); err != nil {
			return nil, &Error{Kind: KindFailed, Detail: "Route 53 answered something unreadable"}
		}
		out = append(out, r.Sets...)
		if !r.Truncated {
			return out, nil
		}
		q = url.Values{"maxitems": {"300"}, "name": {r.NextName}, "type": {r.NextType}}
		if r.NextSetIdf != "" {
			q.Set("identifier", r.NextSetIdf)
		}
	}
	return out, nil
}

// idOf names one value of a record set: "name|type|value".
func idOf(name, typ, value string) string { return name + "|" + typ + "|" + value }

func parseID(id string) (name, typ, value string, ok bool) {
	p := strings.SplitN(id, "|", 3)
	if len(p) != 3 {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

// unescapeName undoes Route 53's \052 style octal escapes in names (a wildcard comes back as \052).
func unescapeName(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 92 && i+4 <= len(s) { // a backslash
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// List returns the panel's record sets one record per value; sets that are not the panel's are listed too (without the marker) so the diff counts them.
func (c *Route53) List(ctx context.Context, zone string) ([]Rec, error) {
	ss, err := c.sets(ctx, zone)
	if err != nil {
		return nil, err
	}
	var out []Rec
	for _, s := range ss {
		if !Supported(s.Type) {
			continue
		}
		name := host(unescapeName(s.Name))
		for _, v := range s.Values {
			r, ok := fromValue(s.Type, name, v)
			if !ok {
				continue
			}
			r.ID, r.TTL = idOf(name, s.Type, v), s.TTL
			if s.SetIdentifier == managedID {
				r.Comment = Marker
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// fromValue turns one Route 53 value into a Rec.
func fromValue(typ, name, v string) (Rec, bool) {
	r := Rec{Name: name, Type: typ}
	f := strings.Fields(v)
	switch typ {
	case "A", "AAAA":
		r.Content = strings.TrimSpace(v)
	case "CNAME", "NS":
		r.Content = host(v)
	case "TXT":
		r.Content = joinTXT(v)
	case "MX":
		if len(f) != 2 {
			return r, false
		}
		p, err := strconv.Atoi(f[0])
		if err != nil {
			return r, false
		}
		r.Priority, r.Content = &p, host(f[1])
	case "SRV":
		if len(f) != 4 {
			return r, false
		}
		n := [3]int{}
		for i := range n {
			x, err := strconv.Atoi(f[i])
			if err != nil {
				return r, false
			}
			n[i] = x
		}
		r.Data = map[string]any{"priority": n[0], "weight": n[1], "port": n[2], "target": host(f[3])}
	case "CAA":
		if len(f) < 3 {
			return r, false
		}
		fl, err := strconv.Atoi(f[0])
		if err != nil {
			return r, false
		}
		r.Data = map[string]any{"flags": fl, "tag": strings.ToLower(f[1]), "value": strings.Trim(strings.Join(f[2:], " "), `"`)}
	default:
		return r, false
	}
	return r, true
}

// joinTXT reads Route 53's form of a TXT value, one or more quoted strings of at most 255 bytes, as the text they make together.
func joinTXT(v string) string {
	var out strings.Builder
	in := false
	esc := false
	for _, c := range v {
		switch {
		case esc:
			out.WriteRune(c)
			esc = false
		case c == '\\' && in:
			esc = true
		case c == '"':
			in = !in
		case in:
			out.WriteRune(c)
		}
	}
	return out.String()
}

// txtValue is the plain text as Route 53 takes it: quoted strings of at most 255 bytes.
func txtValue(s string) string {
	var parts []string
	for len(s) > 255 {
		parts = append(parts, s[:255])
		s = s[255:]
	}
	parts = append(parts, s)
	for i, p := range parts {
		p = strings.ReplaceAll(strings.ReplaceAll(p, `\`, `\\`), `"`, `\"`)
		parts[i] = `"` + p + `"`
	}
	return strings.Join(parts, " ")
}

// value is a record's value in Route 53's form.
func value(r Rec) string {
	switch r.Type {
	case "CNAME", "NS":
		return host(r.Content) + "."
	case "TXT":
		return txtValue(r.Content)
	case "MX":
		p := 0
		if r.Priority != nil {
			p = *r.Priority
		}
		return fmt.Sprintf("%d %s.", p, host(r.Content))
	case "SRV":
		return fmt.Sprintf("%s %s %s %s.", num(r.Data["priority"]), num(r.Data["weight"]), num(r.Data["port"]), host(fmt.Sprint(r.Data["target"])))
	case "CAA":
		return fmt.Sprintf("%s %s %q", num(r.Data["flags"]), strings.ToLower(fmt.Sprint(r.Data["tag"])), strings.Trim(fmt.Sprint(r.Data["value"]), `"`))
	}
	return strings.TrimSpace(r.Content)
}

func ttlOf(r Rec) int {
	if r.TTL < 60 {
		return 300 // "automatic"
	}
	return r.TTL
}

// change sends one ChangeResourceRecordSets call for the panel's record set of name and type: an UPSERT with these values, or a DELETE (which Route 53 only takes
// when the set is described exactly as it is: ttl and values).
func (c *Route53) change(ctx context.Context, zone, action, name, typ string, ttl int, values []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><ChangeResourceRecordSetsRequest xmlns=%q><ChangeBatch><Changes><Change><Action>%s</Action><ResourceRecordSet>`, r53NS, action)
	fmt.Fprintf(&b, `<Name>%s</Name><Type>%s</Type><SetIdentifier>%s</SetIdentifier><Weight>1</Weight><TTL>%d</TTL><ResourceRecords>`, xmlEscape(name+"."), typ, managedID, ttl)
	for _, v := range values {
		fmt.Fprintf(&b, "<ResourceRecord><Value>%s</Value></ResourceRecord>", xmlEscape(v))
	}
	b.WriteString("</ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>")
	_, err := c.do(ctx, http.MethodPost, "hostedzone/"+zone+"/rrset", nil, []byte(b.String()))
	var e *Error
	if errors.As(err, &e) && e.Kind == KindFailed && strings.Contains(e.Detail, "InvalidChangeBatch") && action == "UPSERT" {
		return &Error{Kind: KindFailed, Detail: "the zone has its own record set " + name + " " + typ + " that the panel does not manage: remove it at Route 53, or the panel's record. (" + e.Detail + ")"}
	}
	return err
}

// managedSet returns the panel's record set of that name and type, or nil.
func (c *Route53) managedSet(ctx context.Context, zone, name, typ string) (*r53Set, error) {
	ss, err := c.sets(ctx, zone)
	if err != nil {
		return nil, err
	}
	for i := range ss {
		if host(unescapeName(ss[i].Name)) == name && ss[i].Type == typ && ss[i].SetIdentifier == managedID {
			return &ss[i], nil
		}
	}
	return nil, nil
}

// Create adds the value to the panel's record set of its name and type. The zone's own apex NS set is left as it is (Route 53 owns it).
func (c *Route53) Create(ctx context.Context, zone string, r Rec) error {
	name := host(r.Name)
	if r.Type == "NS" {
		if z, err := c.zoneName(ctx, zone); err == nil && z == name {
			return nil // the zone's own name servers: Route 53 made them and keeps them
		}
	}
	set, err := c.managedSet(ctx, zone, name, r.Type)
	if err != nil {
		return err
	}
	var values []string
	if set != nil {
		values = slices.Clone(set.Values)
	}
	if v := value(r); !slices.Contains(values, v) {
		values = append(values, v)
	}
	return c.change(ctx, zone, "UPSERT", name, r.Type, ttlOf(r), values)
}

func (c *Route53) zoneName(ctx context.Context, zone string) (string, error) {
	raw, err := c.do(ctx, http.MethodGet, "hostedzone/"+zone, nil, nil)
	if err != nil {
		return "", err
	}
	var r struct {
		Z r53Zone `xml:"HostedZone"`
	}
	if err := xml.Unmarshal(raw, &r); err != nil {
		return "", err
	}
	return host(r.Z.Name), nil
}

// Update replaces one value: the old one goes, the new one is added (with its TTL).
func (c *Route53) Update(ctx context.Context, zone, id string, r Rec) error {
	if err := c.Delete(ctx, zone, id); err != nil {
		return err
	}
	return c.Create(ctx, zone, r)
}

// Delete removes one value of the panel's record set, and the set itself when it was the last.
func (c *Route53) Delete(ctx context.Context, zone, id string) error {
	name, typ, v, ok := parseID(id)
	if !ok {
		return &Error{Kind: KindFailed, Detail: "an id this backend did not make"}
	}
	set, err := c.managedSet(ctx, zone, name, typ)
	if err != nil {
		return err
	}
	if set == nil || !slices.Contains(set.Values, v) {
		return nil // gone already, or not the panel's: nothing to remove
	}
	var rest []string
	for _, x := range set.Values {
		if x != v {
			rest = append(rest, x)
		}
	}
	if len(rest) == 0 {
		return c.change(ctx, zone, "DELETE", name, typ, set.TTL, set.Values)
	}
	return c.change(ctx, zone, "UPSERT", name, typ, set.TTL, rest)
}
