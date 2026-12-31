package billing

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/siyamex/XCP/internal/validate"
)

// Domain registrars (ADR-0177). With one set, a paid domain order is registered there, and a paid renewal renews it; with none, the admin
// does it by hand and marks the order done, as before.

// Registrar registers, renews and transfers in domains, and sets their name servers (ADR-0211).
type Registrar interface {
	Register(ctx context.Context, domain string, years int, contact Profile, email string, nameservers []string) error
	Renew(ctx context.Context, domain string, years int) error
	Transfer(ctx context.Context, domain string, years int, authCode string, contact Profile, email string) error
	Nameservers(ctx context.Context, domain string) ([]string, error)
	SetNameservers(ctx context.Context, domain string, nameservers []string) error
	// ADR-0223: what the registrar has, the transfer lock, privacy, the transfer code, and the holder.
	Info(ctx context.Context, domain string) (DomainInfo, error)
	SetLock(ctx context.Context, domain string, on bool) error
	SetPrivacy(ctx context.Context, domain string, on bool, email string) error
	AuthCode(ctx context.Context, domain string) (string, error) // errByHand when the API has no way
	SetContact(ctx context.Context, domain string, contact Profile, email string) error
}

// Namecheap's API addresses; tests point registrarAPI elsewhere.
const (
	NamecheapLive    = "https://api.namecheap.com/xml.response"
	NamecheapSandbox = "https://api.sandbox.namecheap.com/xml.response"
	registrarAD      = "xcp store registrar key"
)

// RegistrarConf is the saved registrar, its API key sealed.
type RegistrarConf struct {
	Kind        string   `json:"kind"`                  // namecheap, one of registrarKinds, or bridge
	URL         string   `json:"url,omitempty"`         // bridge: its address; KeySealed is its secret
	Nameservers []string `json:"nameservers,omitempty"` // given to each new domain; none: the registrar's own
	APIUser     string   `json:"api_user"`
	Username    string   `json:"username"`
	ClientIP    string   `json:"client_ip"` // the address Namecheap has on its allow list: this server's public IPv4
	KeySealed   []byte   `json:"key_sealed"`
	Sandbox     bool     `json:"sandbox"`
}

// RegistrarInput sets the registrar: an empty kind turns it off, an empty key keeps the saved one.
type RegistrarInput struct {
	Kind        string   `json:"kind"`
	URL         string   `json:"url"`
	Nameservers []string `json:"nameservers"`
	APIUser     string   `json:"api_user"`
	Username    string   `json:"username"` // empty: the API user
	ClientIP    string   `json:"client_ip"`
	APIKey      string   `json:"api_key"`
	Sandbox     bool     `json:"sandbox"`
}

// RegistrarView is what the admin sees: never the key.
type RegistrarView struct {
	Kind        string   `json:"kind"`
	URL         string   `json:"url"`
	Nameservers []string `json:"nameservers"`
	APIUser     string   `json:"api_user"`
	Username    string   `json:"username"`
	ClientIP    string   `json:"client_ip"`
	KeySet      bool     `json:"key_set"`
	Sandbox     bool     `json:"sandbox"`
}

var registrarUserRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func (s *Service) setRegistrar(st *stored, in RegistrarInput) error {
	ns, err := cleanNameservers(in.Nameservers, 0)
	if err != nil {
		return err
	}
	switch in.Kind = strings.TrimSpace(in.Kind); in.Kind {
	case "":
		st.Registrar = nil
		return nil
	case "namecheap":
	case "bridge":
		return s.setRegistrarBridge(st, in, ns)
	default:
		if _, ok := registrarKinds[in.Kind]; ok {
			return s.setRegistrarAPI(st, in, ns)
		}
		return bad("registrar", "the registrar is namecheap, namecom, openprovider, porkbun, spaceship, bridge, or none")
	}
	rc := RegistrarConf{Kind: "namecheap", Nameservers: ns, APIUser: strings.TrimSpace(in.APIUser), Username: strings.TrimSpace(in.Username), ClientIP: strings.TrimSpace(in.ClientIP), Sandbox: in.Sandbox}
	if rc.Username == "" {
		rc.Username = rc.APIUser
	}
	if !registrarUserRe.MatchString(rc.APIUser) || !registrarUserRe.MatchString(rc.Username) {
		return bad("registrar", "the API user and user name of your Namecheap account")
	}
	if ip := net.ParseIP(rc.ClientIP); ip == nil || ip.To4() == nil {
		return bad("registrar", "this server's public IPv4 address, as allowed in Namecheap's API settings")
	}
	if st.Registrar != nil && st.Registrar.Kind == rc.Kind {
		rc.KeySealed = st.Registrar.KeySealed
	}
	if k := strings.TrimSpace(in.APIKey); k != "" {
		if len(k) > 200 || strings.ContainsAny(k, " \t\r\n") {
			return bad("registrar", "the API key of your Namecheap account")
		}
		rc.KeySealed = s.box.Seal([]byte(k), []byte(registrarAD))
	}
	if len(rc.KeySealed) == 0 {
		return bad("registrar", "the API key of your Namecheap account")
	}
	st.Registrar = &rc
	return nil
}

func registrarView(rc *RegistrarConf) RegistrarView {
	if rc == nil {
		return RegistrarView{}
	}
	return RegistrarView{Kind: rc.Kind, URL: rc.URL, Nameservers: rc.Nameservers, APIUser: rc.APIUser, Username: rc.Username, ClientIP: rc.ClientIP, KeySet: len(rc.KeySealed) > 0, Sandbox: rc.Sandbox}
}

// registrar returns the registrar that is set and its name, or nil when domains are registered by hand.
func (s *Service) registrar(ctx context.Context) (Registrar, string, error) {
	st, err := s.stored(ctx)
	if err != nil || st.Registrar == nil {
		return nil, "", err
	}
	key, err := s.box.Open(st.Registrar.KeySealed, []byte(registrarAD))
	if err != nil {
		return nil, "", err
	}
	if st.Registrar.Kind == "bridge" {
		return &bridgeRegistrar{s: s, url: st.Registrar.URL, secret: string(key)}, "bridge", nil
	}
	if k, ok := registrarKinds[st.Registrar.Kind]; ok {
		a := restAPI{title: k.title, base: k.live, hc: s.hc}
		if st.Registrar.Sandbox {
			a.base = k.sandbox
		}
		if s.registrarAPI != "" {
			a.base = s.registrarAPI
		}
		return k.client(a, st.Registrar.APIUser, string(key)), st.Registrar.Kind, nil
	}
	base := NamecheapLive
	if st.Registrar.Sandbox {
		base = NamecheapSandbox
	}
	if s.registrarAPI != "" {
		base = s.registrarAPI
	}
	return &namecheap{base: base, apiUser: st.Registrar.APIUser, username: st.Registrar.Username, clientIP: st.Registrar.ClientIP, key: string(key), hc: s.hc}, st.Registrar.Kind, nil
}

// registrantPhone is the form registrars take: +country code, a dot, the number.
var registrantPhone = regexp.MustCompile(`^\+[0-9]{1,3}\.[0-9]{4,14}$`)

// checkRegistrant refuses details a registrar would refuse; the field names are those of the domain order.
func checkRegistrant(p Profile) error {
	switch {
	case p.Name == "":
		return bad("buyer.name", "the domain holder's name")
	case p.Address == "":
		return bad("buyer.address", "the domain holder's street address")
	case p.City == "":
		return bad("buyer.city", "the domain holder's city")
	case p.Postcode == "":
		return bad("buyer.postcode", "the domain holder's postcode")
	case p.Country == "":
		return bad("buyer.country", "the domain holder's country")
	case !registrantPhone.MatchString(p.Phone):
		return bad("buyer.phone", "a phone number like +1.5555551234: plus, country code, a dot, the number")
	}
	return nil
}

// namecheap is Namecheap's XML API. The key goes in a POST body, never in an address that could be logged.
type namecheap struct {
	base, apiUser, username, clientIP, key string
	hc                                     *http.Client
}

type namecheapResponse struct {
	Status string `xml:"Status,attr"`
	Errors []struct {
		Number string `xml:"Number,attr"`
		Text   string `xml:",chardata"`
	} `xml:"Errors>Error"`
	Create struct {
		Registered string `xml:"Registered,attr"`
	} `xml:"CommandResponse>DomainCreateResult"`
	Renew struct {
		Renew string `xml:"Renew,attr"`
	} `xml:"CommandResponse>DomainRenewResult"`
	Transfer struct {
		Transfer string `xml:"Transfer,attr"`
	} `xml:"CommandResponse>DomainTransferCreateResult"`
	DNSList struct {
		Nameservers []string `xml:"Nameserver"`
	} `xml:"CommandResponse>DomainDNSGetListResult"`
	DNSSet struct {
		Updated string `xml:"Updated,attr"`
	} `xml:"CommandResponse>DomainDNSSetCustomResult"`
	Info struct { // ADR-0223
		Status  string `xml:"Status,attr"`
		Expired string `xml:"DomainDetails>ExpiredDate"`
		Guard   struct {
			Enabled string `xml:"Enabled,attr"`
			ID      string `xml:"ID"`
		} `xml:"Whoisguard"`
	} `xml:"CommandResponse>DomainGetInfoResult"`
	Lock struct {
		Status string `xml:"RegistrarLockStatus,attr"`
	} `xml:"CommandResponse>DomainGetRegistrarLockResult"`
	SetLock  namecheapOK `xml:"CommandResponse>DomainSetRegistrarLockResult"`
	GuardOn  namecheapOK `xml:"CommandResponse>WhoisguardEnableResult"`
	GuardOff namecheapOK `xml:"CommandResponse>WhoisguardDisableResult"`
	Contacts namecheapOK `xml:"CommandResponse>DomainSetContactResult"`
}

type namecheapOK struct {
	OK string `xml:"IsSuccess,attr"`
}

func (n *namecheap) call(ctx context.Context, command string, f url.Values) (namecheapResponse, error) {
	var out namecheapResponse
	f.Set("ApiUser", n.apiUser)
	f.Set("ApiKey", n.key)
	f.Set("UserName", n.username)
	f.Set("ClientIp", n.clientIP)
	f.Set("Command", command)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.base, strings.NewReader(f.Encode()))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := n.hc.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return out, err
	}
	if res.StatusCode != http.StatusOK {
		return out, fmt.Errorf("namecheap: HTTP %d", res.StatusCode)
	}
	if err := xml.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("namecheap: %w", err)
	}
	if !strings.EqualFold(out.Status, "OK") {
		msgs := make([]string, 0, len(out.Errors))
		for _, e := range out.Errors {
			msgs = append(msgs, strings.TrimSpace(e.Text)+" ("+e.Number+")")
		}
		if len(msgs) == 0 {
			msgs = append(msgs, "status "+out.Status)
		}
		return out, errors.New("namecheap: " + strings.Join(msgs, "; "))
	}
	return out, nil
}

func (n *namecheap) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	f := url.Values{"DomainName": {domain}, "Years": {strconv.Itoa(years)}}
	if len(ns) > 0 {
		f.Set("Nameservers", strings.Join(ns, ","))
	}
	contactFields(f, p, email)
	res, err := n.call(ctx, "namecheap.domains.create", f)
	if err != nil {
		return err
	}
	if !strings.EqualFold(res.Create.Registered, "true") {
		return errors.New("namecheap: the domain was not registered")
	}
	return nil
}

func (n *namecheap) Renew(ctx context.Context, domain string, years int) error {
	res, err := n.call(ctx, "namecheap.domains.renew", url.Values{"DomainName": {domain}, "Years": {strconv.Itoa(years)}})
	if err != nil {
		return err
	}
	if !strings.EqualFold(res.Renew.Renew, "true") {
		return errors.New("namecheap: the domain was not renewed")
	}
	return nil
}

func (n *namecheap) Transfer(ctx context.Context, domain string, years int, authCode string, _ Profile, _ string) error {
	res, err := n.call(ctx, "namecheap.domains.transfer.create", url.Values{"DomainName": {domain}, "Years": {strconv.Itoa(years)}, "EPPCode": {authCode}})
	if err != nil {
		return err
	}
	if !strings.EqualFold(res.Transfer.Transfer, "true") {
		return errors.New("namecheap: the transfer was not started")
	}
	return nil
}

// sldTLD splits a registrable domain the way Namecheap's DNS commands take it: example and co.uk.
func sldTLD(domain string) url.Values {
	sld, tld, _ := strings.Cut(domain, ".")
	return url.Values{"SLD": {sld}, "TLD": {tld}}
}

func (n *namecheap) Nameservers(ctx context.Context, domain string) ([]string, error) {
	res, err := n.call(ctx, "namecheap.domains.dns.getList", sldTLD(domain))
	if err != nil {
		return nil, err
	}
	return res.DNSList.Nameservers, nil
}

func (n *namecheap) SetNameservers(ctx context.Context, domain string, ns []string) error {
	f := sldTLD(domain)
	f.Set("Nameservers", strings.Join(ns, ","))
	res, err := n.call(ctx, "namecheap.domains.dns.setCustom", f)
	if err != nil {
		return err
	}
	if !strings.EqualFold(res.DNSSet.Updated, "true") {
		return errors.New("namecheap: the name servers were not changed")
	}
	return nil
}

// cleanNameservers checks a list of name servers: host names, none twice, at most 12; at least min of them.
func cleanNameservers(in []string, minimum int) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, n := range in {
		n = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), ".")
		if n == "" {
			continue
		}
		d, err := validate.Domain(n)
		if err != nil || slices.Contains(out, d) {
			return nil, bad("nameservers", "host names such as ns1.example.com, each once")
		}
		out = append(out, d)
	}
	if len(out) > 12 || len(out) < minimum {
		return nil, bad("nameservers", fmt.Sprintf("%d to 12 name servers", max(minimum, 1)))
	}
	return out, nil
}

// bridgeRegistrar is a registrar reached through a bridge that speaks XCP's signed protocol (ADR-0211), like a payment gateway's
// (ADR-0210): any registrar, without a new XCP.
type bridgeRegistrar struct {
	s           *Service
	url, secret string
}

func (b *bridgeRegistrar) do(ctx context.Context, in map[string]any, out any) error {
	if out == nil {
		out = &struct{}{}
	}
	return b.s.postSigned(ctx, b.s.hc, "the registrar bridge", b.url, b.secret, in, out)
}

func (b *bridgeRegistrar) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	return b.do(ctx, map[string]any{"action": "register", "domain": domain, "years": years, "contact": p, "email": email, "nameservers": ns}, nil)
}

func (b *bridgeRegistrar) Renew(ctx context.Context, domain string, years int) error {
	return b.do(ctx, map[string]any{"action": "renew", "domain": domain, "years": years}, nil)
}

func (b *bridgeRegistrar) Transfer(ctx context.Context, domain string, years int, authCode string, p Profile, email string) error {
	return b.do(ctx, map[string]any{"action": "transfer", "domain": domain, "years": years, "auth_code": authCode, "contact": p, "email": email}, nil)
}

func (b *bridgeRegistrar) Nameservers(ctx context.Context, domain string) ([]string, error) {
	var out struct {
		Nameservers []string `json:"nameservers"`
	}
	err := b.do(ctx, map[string]any{"action": "get_nameservers", "domain": domain}, &out)
	return out.Nameservers, err
}

func (b *bridgeRegistrar) SetNameservers(ctx context.Context, domain string, ns []string) error {
	return b.do(ctx, map[string]any{"action": "set_nameservers", "domain": domain, "nameservers": ns}, nil)
}

func (s *Service) setRegistrarBridge(st *stored, in RegistrarInput, ns []string) error {
	rc := RegistrarConf{Kind: "bridge", URL: strings.TrimSpace(in.URL), Nameservers: ns}
	if !gatewayURLOK(rc.URL) {
		return bad("registrar", "the bridge's https:// address (http:// only on this server: localhost or 127.0.0.1)")
	}
	if st.Registrar != nil && st.Registrar.Kind == "bridge" {
		rc.KeySealed = st.Registrar.KeySealed
	}
	if k := strings.TrimSpace(in.APIKey); k != "" {
		if len(k) < 16 {
			return bad("registrar", "a shared secret of at least 16 characters")
		}
		rc.KeySealed = s.box.Seal([]byte(k), []byte(registrarAD))
	}
	if len(rc.KeySealed) == 0 {
		return bad("registrar", "the shared secret both sides sign with")
	}
	st.Registrar = &rc
	return nil
}
