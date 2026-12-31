package billing

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ---- built-in registrars with JSON APIs (ADR-0264): Name.com, Openprovider, Porkbun, Spaceship ----

// registrarKind is a registrar that takes a public name (user or API key) and a secret.
type registrarKind struct {
	title         string
	user, secret  string // what they are called there, for the messages
	live, sandbox string // no sandbox: ""
	client        func(restAPI, string, string) Registrar
}

var registrarKinds = map[string]registrarKind{
	"namecom": {
		title: "Name.com", user: "user name", secret: "API token", live: "https://api.name.com", sandbox: "https://api.dev.name.com",
		client: func(a restAPI, user, secret string) Registrar {
			a.headers = map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+secret))}
			return &nameCom{a}
		},
	},
	"openprovider": {
		title: "Openprovider", user: "user name", secret: "password", live: "https://api.openprovider.eu/v1beta",
		client: func(a restAPI, user, secret string) Registrar {
			return &openprovider{api: a, user: user, password: secret}
		},
	},
	"porkbun": {
		title: "Porkbun", user: "API key", secret: "secret API key", live: "https://api.porkbun.com/api/json/v3",
		client: func(a restAPI, user, secret string) Registrar {
			a.headers = map[string]string{"X-API-Key": user, "X-Secret-API-Key": secret}
			return &porkbun{a}
		},
	},
	"spaceship": {
		title: "Spaceship", user: "API key", secret: "API secret", live: "https://spaceship.dev/api",
		client: func(a restAPI, user, secret string) Registrar {
			a.headers = map[string]string{"X-API-Key": user, "X-API-Secret": secret}
			return &spaceship{api: a, poll: 5 * time.Second}
		},
	},
}

func (s *Service) setRegistrarAPI(st *stored, in RegistrarInput, ns []string) error {
	k := registrarKinds[in.Kind]
	rc := RegistrarConf{Kind: in.Kind, Nameservers: ns, APIUser: strings.TrimSpace(in.APIUser), Sandbox: in.Sandbox && k.sandbox != ""}
	if rc.APIUser == "" || len(rc.APIUser) > 200 || strings.ContainsFunc(rc.APIUser, notPrintable) {
		return bad("registrar", "the "+k.user+" of your "+k.title+" account")
	}
	if st.Registrar != nil && st.Registrar.Kind == rc.Kind {
		rc.KeySealed = st.Registrar.KeySealed
	}
	if key := strings.TrimSpace(in.APIKey); key != "" {
		if len(key) > 300 || strings.ContainsFunc(key, notPrintable) {
			return bad("registrar", "the "+k.secret+" of your "+k.title+" account")
		}
		rc.KeySealed = s.box.Seal([]byte(key), []byte(registrarAD))
	}
	if len(rc.KeySealed) == 0 {
		return bad("registrar", "the "+k.secret+" of your "+k.title+" account")
	}
	st.Registrar = &rc
	return nil
}

// notPrintable finds what cannot go in a header: spaces, control characters, anything not ASCII.
func notPrintable(r rune) bool { return r <= ' ' || r > '~' }

// restAPI calls a registrar's JSON API. Keys go in headers or bodies, never in an address that could be logged.
type restAPI struct {
	title, base string
	headers     map[string]string
	hc          *http.Client
}

// do sends in as JSON and reads the answer into out (nil: not read); an error is in the registrar's own words.
func (a restAPI) do(ctx context.Context, method, path string, in, out any) (http.Header, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range a.headers {
		req.Header.Set(k, v)
	}
	res, err := a.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var e struct {
		Status  any `json:"status"`  // Porkbun: ERROR, even with HTTP 200
		Code    any `json:"code"`    // Openprovider: a number, 0 when all is well
		Message any `json:"message"` // Name.com, Porkbun
		Details any `json:"details"` // Name.com
		Desc    any `json:"desc"`    // Openprovider
		Detail  any `json:"detail"`  // Spaceship
		Data    any `json:"data"`    // Spaceship: the fields it refuses
	}
	_ = json.Unmarshal(raw, &e) // an answer of another shape has no error in it
	code, _ := e.Code.(float64)
	if res.StatusCode >= 300 || code != 0 || e.Status == "ERROR" {
		var msg []string
		for _, v := range []any{e.Message, e.Details, e.Desc, e.Detail} {
			if t, ok := v.(string); ok && t != "" {
				msg = append(msg, t)
			}
		}
		fields, _ := e.Data.([]any)
		for _, f := range fields {
			if m, ok := f.(map[string]any); ok && m["field"] != nil {
				msg = append(msg, fmt.Sprintf("%v: %v", m["field"], m["details"]))
			}
		}
		if len(msg) == 0 {
			msg = append(msg, "HTTP "+strconv.Itoa(res.StatusCode))
		}
		return nil, a.err(truncate(strings.Join(msg, "; "), 400))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return nil, a.err(err.Error())
		}
	}
	return res.Header, nil
}

func (a restAPI) err(msg string) error { return errors.New(a.title + ": " + msg) }

// date reads an end date in any of the forms the registrars use.
func (a restAPI) date(v string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", time.DateOnly} {
		if t, err := time.Parse(layout, v); err == nil && t.Year() > 1 {
			return t, nil
		}
	}
	return time.Time{}, a.err("no expiry date for this domain")
}

// holderNames splits a holder's one name into the two registrars want.
func holderNames(p Profile) (first, last string) {
	first, last, _ = strings.Cut(p.Name, " ")
	if last = strings.TrimSpace(last); last == "" {
		last = first
	}
	return first, last
}

// ---- Name.com (CORE API) ----

type nameCom struct{ api restAPI }

type nameComDomain struct {
	Expires     string   `json:"expireDate"`
	Locked      bool     `json:"locked"`
	Privacy     bool     `json:"privacyEnabled"`
	Nameservers []string `json:"nameservers"`
}

func nameComPath(domain string) string { return "/core/v1/domains/" + url.PathEscape(domain) }

func nameComContacts(p Profile, email string) map[string]any {
	first, last := holderNames(p)
	region := p.Region
	if region == "" {
		region = p.City // required there; Namecheap gets the same
	}
	c := map[string]string{
		"firstName": first, "lastName": last, "companyName": p.Company, "address1": p.Address, "city": p.City, "state": region,
		"zip": p.Postcode, "country": p.Country, "email": email, "phone": strings.Replace(p.Phone, ".", "", 1),
	}
	return map[string]any{"registrant": c, "admin": c, "tech": c, "billing": c}
}

func (n *nameCom) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	// Auto-renewal stays off at every registrar: XCP renews a domain when its renewal is paid.
	d := map[string]any{"domainName": domain, "autorenewEnabled": false, "contacts": nameComContacts(p, email)}
	if len(ns) > 0 {
		d["nameservers"] = ns
	}
	_, err := n.api.do(ctx, http.MethodPost, "/core/v1/domains", map[string]any{"domain": d, "years": years}, nil)
	return err
}

func (n *nameCom) Renew(ctx context.Context, domain string, years int) error {
	_, err := n.api.do(ctx, http.MethodPost, nameComPath(domain)+":renew", map[string]any{"years": years}, nil)
	return err
}

func (n *nameCom) Transfer(ctx context.Context, domain string, _ int, authCode string, p Profile, email string) error {
	_, err := n.api.do(ctx, http.MethodPost, "/core/v1/transfers", map[string]any{"domainName": domain, "authCode": authCode, "contacts": nameComContacts(p, email)}, nil)
	return err
}

func (n *nameCom) get(ctx context.Context, domain string) (nameComDomain, error) {
	var d nameComDomain
	_, err := n.api.do(ctx, http.MethodGet, nameComPath(domain), nil, &d)
	return d, err
}

func (n *nameCom) Nameservers(ctx context.Context, domain string) ([]string, error) {
	d, err := n.get(ctx, domain)
	return d.Nameservers, err
}

func (n *nameCom) SetNameservers(ctx context.Context, domain string, ns []string) error {
	_, err := n.api.do(ctx, http.MethodPost, nameComPath(domain)+":setNameservers", map[string]any{"nameservers": ns}, nil)
	return err
}

func (n *nameCom) Info(ctx context.Context, domain string) (DomainInfo, error) {
	d, err := n.get(ctx, domain)
	if err != nil {
		return DomainInfo{}, err
	}
	end, err := n.api.date(d.Expires)
	return DomainInfo{Expires: end, Status: "Ok", Locked: d.Locked, Privacy: d.Privacy}, err
}

func (n *nameCom) SetLock(ctx context.Context, domain string, on bool) error {
	_, err := n.api.do(ctx, http.MethodPatch, nameComPath(domain), map[string]any{"locked": on}, nil)
	return err
}

func (n *nameCom) SetPrivacy(ctx context.Context, domain string, on bool, _ string) error {
	_, err := n.api.do(ctx, http.MethodPatch, nameComPath(domain), map[string]any{"privacyEnabled": on}, nil)
	return err
}

func (n *nameCom) AuthCode(ctx context.Context, domain string) (string, error) {
	var out struct {
		Code string `json:"authCode"`
	}
	_, err := n.api.do(ctx, http.MethodGet, nameComPath(domain)+":getAuthCode", nil, &out)
	return n.api.code(out.Code, err)
}

func (n *nameCom) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	_, err := n.api.do(ctx, http.MethodPost, nameComPath(domain)+":setContacts", map[string]any{"contacts": nameComContacts(p, email)}, nil)
	return err
}

// code refuses an empty transfer code, which would look like one that works.
func (a restAPI) code(code string, err error) (string, error) {
	if err == nil && code == "" {
		err = a.err("it gave no transfer code")
	}
	return code, err
}

// ---- Openprovider ----

type openprovider struct {
	api            restAPI
	user, password string
}

type openproviderDomain struct {
	ID          int    `json:"id"`
	Status      string `json:"status"`
	Renewal     string `json:"renewal_date"` // when it must be renewed: before the registry's own end for some TLDs
	Expiration  string `json:"expiration_date"`
	Locked      bool   `json:"is_locked"`
	Privacy     bool   `json:"is_private_whois_enabled"`
	Nameservers []struct {
		Name string `json:"name"`
	} `json:"name_servers"`
}

// call signs in first when it has not yet.
func (o *openprovider) call(ctx context.Context, method, path string, in, out any) error {
	if o.api.headers == nil {
		var login struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		if _, err := o.api.do(ctx, http.MethodPost, "/auth/login", map[string]string{"username": o.user, "password": o.password}, &login); err != nil {
			return err
		}
		if login.Data.Token == "" {
			return o.api.err("it gave no token")
		}
		o.api.headers = map[string]string{"Authorization": "Bearer " + login.Data.Token}
	}
	_, err := o.api.do(ctx, method, path, in, out)
	return err
}

func (o *openprovider) find(ctx context.Context, domain string) (openproviderDomain, error) {
	var out struct {
		Data struct {
			Results []openproviderDomain `json:"results"`
		} `json:"data"`
	}
	if err := o.call(ctx, http.MethodGet, "/domains?full_name="+url.QueryEscape(domain), nil, &out); err != nil {
		return openproviderDomain{}, err
	}
	if len(out.Data.Results) != 1 {
		return openproviderDomain{}, o.api.err("this domain is not in the account")
	}
	return out.Data.Results[0], nil
}

// customer makes the holder a contact there and returns its handle.
func (o *openprovider) customer(ctx context.Context, p Profile, email string) (string, error) {
	first, last := holderNames(p)
	cc, number, _ := strings.Cut(p.Phone, ".")
	// shortcut: where the area code ends differs by country and XCP does not know it, so it is the first three digits, as the dialled
	// number stays the same; ask for it apart if a registry refuses one.
	area := number[:min(3, len(number))]
	street, house := splitStreet(p.Address)
	var out struct {
		Data struct {
			Handle string `json:"handle"`
		} `json:"data"`
	}
	err := o.call(ctx, http.MethodPost, "/customers", map[string]any{
		"company_name": p.Company, "email": email,
		"name":    map[string]string{"first_name": first, "last_name": last},
		"address": map[string]string{"street": street, "number": house, "city": p.City, "state": p.Region, "zipcode": p.Postcode, "country": p.Country},
		"phone":   map[string]string{"country_code": cc, "area_code": area, "subscriber_number": number[len(area):]},
	}, &out)
	if err == nil && out.Data.Handle == "" {
		err = o.api.err("it gave no contact handle")
	}
	return out.Data.Handle, err
}

// splitStreet takes the house number off an address: the first or the last word, when it starts with a digit.
func splitStreet(address string) (street, number string) {
	words := strings.Fields(address)
	digit := func(w string) bool { return w[0] >= '0' && w[0] <= '9' }
	switch n := len(words); {
	case n > 1 && digit(words[0]):
		return strings.Join(words[1:], " "), strings.TrimSuffix(words[0], ",")
	case n > 1 && digit(words[n-1]):
		return strings.TrimSuffix(strings.Join(words[:n-1], " "), ","), words[n-1]
	}
	return address, ""
}

func openproviderNS(ns []string) []map[string]any {
	out := make([]map[string]any, len(ns))
	for i, n := range ns {
		out[i] = map[string]any{"name": n, "seq_nr": i + 1}
	}
	return out
}

// order is what registering and transferring share.
func (o *openprovider) order(ctx context.Context, path, domain string, p Profile, email string, more map[string]any) error {
	handle, err := o.customer(ctx, p, email)
	if err != nil {
		return err
	}
	name, tld, _ := strings.Cut(domain, ".")
	in := map[string]any{
		"domain": map[string]string{"name": name, "extension": tld}, "autorenew": "off",
		"owner_handle": handle, "admin_handle": handle, "tech_handle": handle, "billing_handle": handle,
	}
	for k, v := range more {
		in[k] = v
	}
	var out struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := o.call(ctx, http.MethodPost, path, in, &out); err != nil {
		return err
	}
	if out.Data.Status == "FAI" {
		return o.api.err("the order failed there")
	}
	return nil
}

func (o *openprovider) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	more := map[string]any{"period": years, "unit": "y", "ns_group": "dns-openprovider"} // its own name servers
	if len(ns) > 0 {
		delete(more, "ns_group")
		more["name_servers"] = openproviderNS(ns)
	}
	return o.order(ctx, "/domains", domain, p, email, more)
}

// Transfer keeps the domain's name servers, so its website stays up.
func (o *openprovider) Transfer(ctx context.Context, domain string, _ int, authCode string, p Profile, email string) error {
	return o.order(ctx, "/domains/transfer", domain, p, email, map[string]any{"auth_code": authCode, "import_nameservers_from_registry": true})
}

func (o *openprovider) Renew(ctx context.Context, domain string, years int) error {
	d, err := o.find(ctx, domain)
	if err != nil {
		return err
	}
	return o.call(ctx, http.MethodPost, "/domains/"+strconv.Itoa(d.ID)+"/renew", map[string]any{"id": d.ID, "period": years}, nil)
}

func (o *openprovider) change(ctx context.Context, domain string, in map[string]any) error {
	d, err := o.find(ctx, domain)
	if err != nil {
		return err
	}
	return o.call(ctx, http.MethodPut, "/domains/"+strconv.Itoa(d.ID), in, nil)
}

func (o *openprovider) Nameservers(ctx context.Context, domain string) ([]string, error) {
	d, err := o.find(ctx, domain)
	out := make([]string, 0, len(d.Nameservers))
	for _, n := range d.Nameservers {
		out = append(out, n.Name)
	}
	return out, err
}

func (o *openprovider) SetNameservers(ctx context.Context, domain string, ns []string) error {
	return o.change(ctx, domain, map[string]any{"name_servers": openproviderNS(ns)})
}

func (o *openprovider) Info(ctx context.Context, domain string) (DomainInfo, error) {
	d, err := o.find(ctx, domain)
	if err != nil {
		return DomainInfo{}, err
	}
	end, err := o.api.date(d.Renewal)
	if err != nil {
		end, err = o.api.date(d.Expiration)
	}
	return DomainInfo{Expires: end, Status: d.Status, Locked: d.Locked, Privacy: d.Privacy}, err
}

func (o *openprovider) SetLock(ctx context.Context, domain string, on bool) error {
	return o.change(ctx, domain, map[string]any{"is_locked": on})
}

func (o *openprovider) SetPrivacy(ctx context.Context, domain string, on bool, _ string) error {
	return o.change(ctx, domain, map[string]any{"is_private_whois_enabled": on})
}

func (o *openprovider) AuthCode(ctx context.Context, domain string) (string, error) {
	d, err := o.find(ctx, domain)
	if err != nil {
		return "", err
	}
	var out struct {
		Data struct {
			Code string `json:"auth_code"`
		} `json:"data"`
	}
	err = o.call(ctx, http.MethodGet, "/domains/"+strconv.Itoa(d.ID)+"/authcode", nil, &out)
	return o.api.code(out.Data.Code, err)
}

func (o *openprovider) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	handle, err := o.customer(ctx, p, email)
	if err != nil {
		return err
	}
	return o.change(ctx, domain, map[string]any{"owner_handle": handle, "admin_handle": handle, "tech_handle": handle, "billing_handle": handle})
}

// ---- Porkbun ----

type porkbun struct{ api restAPI }

// maxYears: Porkbun registers and renews for the registry's shortest time only, a year for nearly every TLD.
func (b *porkbun) maxYears() int { return 1 }

// buy asks for the price with a dry run, which Porkbun wants repeated to the cent, and buys.
func (b *porkbun) buy(ctx context.Context, op, domain string, years int, in map[string]any) error {
	path := "/domain/" + op + "/" + url.PathEscape(domain)
	in["cost"], in["dryRun"] = 0, true
	var quote struct {
		Cost     int64  `json:"cost"`
		Duration int    `json:"duration"`
		Would    bool   `json:"wouldSucceed"`
		Message  string `json:"message"`
	}
	if _, err := b.api.do(ctx, http.MethodPost, path, in, &quote); err != nil {
		return err
	}
	if !quote.Would {
		return b.api.err(quote.Message)
	}
	if quote.Duration != years {
		return b.api.err(fmt.Sprintf("it sells this domain for %s at a time, not %s; nothing was bought", yearsText(quote.Duration), yearsText(years)))
	}
	delete(in, "dryRun")
	in["cost"] = quote.Cost
	_, err := b.api.do(ctx, http.MethodPost, path, in, nil)
	return err
}

// Register buys the domain in the account's own name, which is all Porkbun's API does, and then makes the customer its holder.
func (b *porkbun) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	if err := b.buy(ctx, "create", domain, years, map[string]any{"agreeToTerms": "yes"}); err != nil {
		return err
	}
	_, err := b.api.do(ctx, http.MethodPost, "/domain/updateAutoRenew/"+url.PathEscape(domain), map[string]string{"status": "off"}, nil)
	err = errors.Join(err, b.SetContact(ctx, domain, p, email))
	if len(ns) > 0 {
		err = errors.Join(err, b.SetNameservers(ctx, domain, ns))
	}
	if err != nil {
		return fmt.Errorf("the domain is registered, but not all of it is set up; finish it at Porkbun: %w", err)
	}
	return nil
}

func (b *porkbun) Renew(ctx context.Context, domain string, years int) error {
	return b.buy(ctx, "renew", domain, years, map[string]any{})
}

func (b *porkbun) Transfer(ctx context.Context, domain string, years int, authCode string, _ Profile, _ string) error {
	return b.buy(ctx, "transfer", domain, years, map[string]any{"authCode": authCode})
}

func (b *porkbun) Nameservers(ctx context.Context, domain string) ([]string, error) {
	var out struct {
		NS []string `json:"ns"`
	}
	_, err := b.api.do(ctx, http.MethodGet, "/domain/getNs/"+url.PathEscape(domain), nil, &out)
	return out.NS, err
}

func (b *porkbun) SetNameservers(ctx context.Context, domain string, ns []string) error {
	_, err := b.api.do(ctx, http.MethodPost, "/domain/updateNs/"+url.PathEscape(domain), map[string]any{"ns": ns}, nil)
	return err
}

func (b *porkbun) Info(ctx context.Context, domain string) (DomainInfo, error) {
	var out struct {
		Domain struct {
			Status  string `json:"status"`
			Expires string `json:"expireDate"`
			Lock    any    `json:"securityLock"` // 1 or "1"
			Privacy any    `json:"whoisPrivacy"`
		} `json:"domain"`
	}
	if _, err := b.api.do(ctx, http.MethodGet, "/domain/get/"+url.PathEscape(domain), nil, &out); err != nil {
		return DomainInfo{}, err
	}
	end, err := b.api.date(out.Domain.Expires)
	return DomainInfo{Expires: end, Status: out.Domain.Status, Locked: fmt.Sprint(out.Domain.Lock) == "1", Privacy: fmt.Sprint(out.Domain.Privacy) == "1"}, err
}

// The lock, privacy and the transfer code are on Porkbun's website only.
func (b *porkbun) SetLock(context.Context, string, bool) error            { return errByHand }
func (b *porkbun) SetPrivacy(context.Context, string, bool, string) error { return errByHand }
func (b *porkbun) AuthCode(context.Context, string) (string, error)       { return "", errByHand }

func (b *porkbun) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	first, last := holderNames(p)
	cc, number, _ := strings.Cut(strings.TrimPrefix(p.Phone, "+"), ".")
	_, err := b.api.do(ctx, http.MethodPost, "/domain/updateContacts/"+url.PathEscape(domain), map[string]any{"contact": map[string]string{
		"firstName": first, "lastName": last, "organization": p.Company, "address1": p.Address, "city": p.City, "state": p.Region,
		"postalCode": p.Postcode, "country": p.Country, "phone": number, "phoneCountryCode": cc, "email": email,
	}}, nil)
	return err
}

// ---- Spaceship ----

type spaceship struct {
	api  restAPI
	poll time.Duration // between questions about an order still being worked on
}

// spaceshipPolls: with 5 seconds between them an order gets two minutes.
const spaceshipPolls = 24

func spaceshipPath(domain string) string { return "/v1/domains/" + url.PathEscape(domain) }

// order sends an order, which Spaceship works on after answering, and waits for its end; done is false when it is still at it.
func (s *spaceship) order(ctx context.Context, path string, in any) (done bool, err error) {
	h, err := s.api.do(ctx, http.MethodPost, path, in, nil)
	if err != nil {
		return false, err
	}
	id := h.Get("spaceship-async-operationid")
	if id == "" {
		return false, s.api.err("it gave no number for the order")
	}
	for range spaceshipPolls {
		var op struct {
			Status  string          `json:"status"`
			Details json.RawMessage `json:"details"`
		}
		if _, err := s.api.do(ctx, http.MethodGet, "/v1/async-operations/"+url.PathEscape(id), nil, &op); err != nil {
			return false, err
		}
		switch op.Status {
		case "success":
			return true, nil
		case "failed":
			return false, s.api.err("the order failed: " + truncate(string(op.Details), 300))
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(s.poll):
		}
	}
	return false, nil
}

var errSpaceshipSlow = errors.New("the order is still being worked on at Spaceship: check there")

func (s *spaceship) contact(ctx context.Context, p Profile, email string) (map[string]string, error) {
	first, last := holderNames(p)
	in := map[string]string{"firstName": first, "lastName": last, "email": email, "address1": p.Address, "city": p.City, "country": p.Country, "phone": p.Phone}
	for k, v := range map[string]string{"organization": p.Company, "stateProvince": p.Region, "postalCode": p.Postcode} {
		if v != "" {
			in[k] = v
		}
	}
	var out struct {
		ID string `json:"contactId"`
	}
	if _, err := s.api.do(ctx, http.MethodPut, "/v1/contacts", in, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, s.api.err("it gave no contact number")
	}
	return map[string]string{"registrant": out.ID, "admin": out.ID, "tech": out.ID, "billing": out.ID}, nil
}

func (s *spaceship) Register(ctx context.Context, domain string, years int, p Profile, email string, ns []string) error {
	contacts, err := s.contact(ctx, p, email)
	if err != nil {
		return err
	}
	done, err := s.order(ctx, spaceshipPath(domain), map[string]any{
		"autoRenew": false, "years": years, "privacyProtection": map[string]any{"level": "high", "userConsent": true}, "contacts": contacts,
	})
	if err != nil {
		return err
	}
	if !done {
		return errSpaceshipSlow
	}
	if len(ns) > 0 {
		if err := s.SetNameservers(ctx, domain, ns); err != nil {
			return fmt.Errorf("the domain is registered, but its name servers are not set: %w", err)
		}
	}
	return nil
}

type spaceshipDomain struct {
	Expires  string   `json:"expirationDate"`
	Status   string   `json:"lifecycleStatus"`
	EPP      []string `json:"eppStatuses"`
	Security struct {
		Level string `json:"level"`
	} `json:"privacyProtection"`
	Nameservers struct {
		Hosts []string `json:"hosts"`
	} `json:"nameservers"`
}

func (s *spaceship) get(ctx context.Context, domain string) (spaceshipDomain, error) {
	var d spaceshipDomain
	_, err := s.api.do(ctx, http.MethodGet, spaceshipPath(domain), nil, &d)
	return d, err
}

// Renew names the end it renews from, so an order sent twice renews once.
func (s *spaceship) Renew(ctx context.Context, domain string, years int) error {
	d, err := s.get(ctx, domain)
	if err != nil {
		return err
	}
	done, err := s.order(ctx, spaceshipPath(domain)+"/renew", map[string]any{"years": years, "currentExpirationDate": d.Expires})
	if err == nil && !done {
		err = errSpaceshipSlow
	}
	return err
}

// Transfer is started when Spaceship took it and did not refuse it within two minutes: transfers take days.
func (s *spaceship) Transfer(ctx context.Context, domain string, _ int, authCode string, p Profile, email string) error {
	contacts, err := s.contact(ctx, p, email)
	if err != nil {
		return err
	}
	_, err = s.order(ctx, spaceshipPath(domain)+"/transfer", map[string]any{
		"autoRenew": false, "privacyProtection": map[string]any{"level": "high", "userConsent": true}, "contacts": contacts, "authCode": authCode,
	})
	return err
}

func (s *spaceship) Nameservers(ctx context.Context, domain string) ([]string, error) {
	d, err := s.get(ctx, domain)
	return d.Nameservers.Hosts, err
}

func (s *spaceship) SetNameservers(ctx context.Context, domain string, ns []string) error {
	_, err := s.api.do(ctx, http.MethodPut, spaceshipPath(domain)+"/nameservers", map[string]any{"provider": "custom", "hosts": ns}, nil)
	return err
}

func (s *spaceship) Info(ctx context.Context, domain string) (DomainInfo, error) {
	d, err := s.get(ctx, domain)
	if err != nil {
		return DomainInfo{}, err
	}
	end, err := s.api.date(d.Expires)
	return DomainInfo{Expires: end, Status: d.Status, Locked: strings.Contains(strings.Join(d.EPP, " "), "clientTransferProhibited"), Privacy: d.Security.Level == "high"}, err
}

func (s *spaceship) SetLock(ctx context.Context, domain string, on bool) error {
	_, err := s.api.do(ctx, http.MethodPut, spaceshipPath(domain)+"/transfer/lock", map[string]any{"isLocked": on}, nil)
	return err
}

func (s *spaceship) SetPrivacy(ctx context.Context, domain string, on bool, _ string) error {
	level := "public"
	if on {
		level = "high"
	}
	_, err := s.api.do(ctx, http.MethodPut, spaceshipPath(domain)+"/privacy/preference", map[string]any{"privacyLevel": level, "userConsent": true}, nil)
	return err
}

func (s *spaceship) AuthCode(ctx context.Context, domain string) (string, error) {
	var out struct {
		Code string `json:"authCode"`
	}
	_, err := s.api.do(ctx, http.MethodGet, spaceshipPath(domain)+"/transfer/auth-code", nil, &out)
	return s.api.code(out.Code, err)
}

func (s *spaceship) SetContact(ctx context.Context, domain string, p Profile, email string) error {
	contacts, err := s.contact(ctx, p, email)
	if err != nil {
		return err
	}
	_, err = s.api.do(ctx, http.MethodPut, spaceshipPath(domain)+"/contacts", contacts, nil)
	return err
}
