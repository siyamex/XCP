package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// VIESAPI is the European Commission's VAT number check.
const VIESAPI = "https://ec.europa.eu/taxation_customs/vies/rest-api"

// UseVIESAPI points VAT number checks at another address ("" for VIES itself).
func (s *Service) UseVIESAPI(base string) { s.viesAPI = strings.TrimRight(base, "/") }

type viesResult struct {
	valid bool
	at    time.Time
}

// viesCache remembers answers: a valid number for a day, an invalid one for an hour. Errors are not kept.
type viesCache struct {
	mu sync.Mutex
	m  map[string]viesResult
}

// vatValid tells whether VIES knows an EU VAT number. Not reached, or no answer, is not valid: the seller then charges VAT,
// which is never wrong for them, where a reverse charge on a bad number makes them owe the tax (B5).
func (s *Service) vatValid(ctx context.Context, country, number string) bool {
	cc := country
	if cc == "GR" {
		cc = "EL" // Greece's VAT prefix
	}
	number = strings.TrimPrefix(strings.TrimPrefix(number, cc), country)
	if number == "" {
		return false
	}
	key := cc + number
	s.vies.mu.Lock()
	r, ok := s.vies.m[key]
	s.vies.mu.Unlock()
	if ok && (r.valid && s.now().Sub(r.at) < 24*time.Hour || !r.valid && s.now().Sub(r.at) < time.Hour) {
		return r.valid
	}
	valid, err := s.askVIES(ctx, cc, number)
	if err != nil {
		s.log.Warn("VAT number check failed; VAT is charged", "country", cc, "err", err)
		return false
	}
	s.vies.mu.Lock()
	if s.vies.m == nil {
		s.vies.m = map[string]viesResult{}
	}
	s.vies.m[key] = viesResult{valid, s.now()}
	s.vies.mu.Unlock()
	return valid
}

func (s *Service) askVIES(ctx context.Context, cc, number string) (bool, error) {
	base := s.viesAPI
	if base == "" {
		base = VIESAPI
	}
	body, _ := json.Marshal(map[string]string{"countryCode": cc, "vatNumber": number})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/check-vat-number", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := s.hc.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, &httpStatusError{res.StatusCode}
	}
	var out struct {
		Valid     bool   `json:"valid"`
		UserError string `json:"userError"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 1<<16)).Decode(&out); err != nil {
		return false, err
	}
	if !out.Valid && out.UserError != "" && out.UserError != "VALID" && out.UserError != "INVALID" {
		return false, &viesError{out.UserError} // the member state's service is down, or too busy: ask again later
	}
	return out.Valid, nil
}

type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string { return "VIES answered " + http.StatusText(e.code) }

type viesError struct{ code string }

func (e *viesError) Error() string { return "VIES: " + e.code }
