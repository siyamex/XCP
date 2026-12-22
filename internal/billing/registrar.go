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
	"strconv"
	"strings"
)

// Domain registrars (ADR-0177). With one set, a paid domain order is registered there, and a paid renewal renews it; with none, the admin
// does it by hand and marks the order done, as before.

// Registrar registers and renews domains.
type Registrar interface {
	Register(ctx context.Context, domain string, years int, contact Profile, email string) error
	Renew(ctx context.Context, domain string, years int) error
}

// Namecheap's API addresses; tests point registrarAPI elsewhere.
const (
	NamecheapLive    = "https://api.namecheap.com/xml.response"
	NamecheapSandbox = "https://api.sandbox.namecheap.com/xml.response"
	registrarAD      = "xcp store registrar key"
)

// RegistrarConf is the saved registrar, its API key sealed.
type RegistrarConf struct {
	Kind      string `json:"kind"` // namecheap
	APIUser   string `json:"api_user"`
	Username  string `json:"username"`
	ClientIP  string `json:"client_ip"` // the address Namecheap has on its allow list: this server's public IPv4
	KeySealed []byte `json:"key_sealed"`
	Sandbox   bool   `json:"sandbox"`
}

// RegistrarInput sets the registrar: an empty kind turns it off, an empty key keeps the saved one.
type RegistrarInput struct {
	Kind     string `json:"kind"`
	APIUser  string `json:"api_user"`
	Username string `json:"username"` // empty: the API user
	ClientIP string `json:"client_ip"`
	APIKey   string `json:"api_key"`
	Sandbox  bool   `json:"sandbox"`
}

// RegistrarView is what the admin sees: never the key.
type RegistrarView struct {
	Kind     string `json:"kind"`
	APIUser  string `json:"api_user"`
	Username string `json:"username"`
	ClientIP string `json:"client_ip"`
	KeySet   bool   `json:"key_set"`
	Sandbox  bool   `json:"sandbox"`
}

var registrarUserRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func (s *Service) setRegistrar(st *stored, in RegistrarInput) error {
	switch strings.TrimSpace(in.Kind) {
	case "":
		st.Registrar = nil
		return nil
	case "namecheap":
	default:
		return bad("registrar", "the registrar is namecheap, or none")
	}
	rc := RegistrarConf{Kind: "namecheap", APIUser: strings.TrimSpace(in.APIUser), Username: strings.TrimSpace(in.Username), ClientIP: strings.TrimSpace(in.ClientIP), Sandbox: in.Sandbox}
	if rc.Username == "" {
		rc.Username = rc.APIUser
	}
	if !registrarUserRe.MatchString(rc.APIUser) || !registrarUserRe.MatchString(rc.Username) {
		return bad("registrar", "the API user and user name of your Namecheap account")
	}
	if ip := net.ParseIP(rc.ClientIP); ip == nil || ip.To4() == nil {
		return bad("registrar", "this server's public IPv4 address, as allowed in Namecheap's API settings")
	}
	if st.Registrar != nil {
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
	return RegistrarView{Kind: rc.Kind, APIUser: rc.APIUser, Username: rc.Username, ClientIP: rc.ClientIP, KeySet: len(rc.KeySealed) > 0, Sandbox: rc.Sandbox}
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

func (n *namecheap) Register(ctx context.Context, domain string, years int, p Profile, email string) error {
	f := url.Values{"DomainName": {domain}, "Years": {strconv.Itoa(years)}}
	first, last, _ := strings.Cut(p.Name, " ")
	if last = strings.TrimSpace(last); last == "" {
		last = first
	}
	region := p.Region
	if region == "" {
		region = p.City
	}
	for _, role := range []string{"Registrant", "Tech", "Admin", "AuxBilling"} {
		f.Set(role+"FirstName", first)
		f.Set(role+"LastName", last)
		f.Set(role+"Address1", p.Address)
		f.Set(role+"City", p.City)
		f.Set(role+"StateProvince", region)
		f.Set(role+"PostalCode", p.Postcode)
		f.Set(role+"Country", p.Country)
		f.Set(role+"Phone", p.Phone)
		f.Set(role+"EmailAddress", email)
		if p.Company != "" {
			f.Set(role+"OrganizationName", p.Company)
		}
	}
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
