package billing

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ---- more registrars, each for some TLDs (ADR-0224) ----

// TLDRegistrar is a registrar bridge (ADR-0211) that registers, renews and manages the domains of some TLDs instead of the main
// registrar: a module for any registrar, in any language, without a new XCP.
type TLDRegistrar struct {
	Name      string   `json:"name"` // its domains record "bridge:<name>" as their registrar
	URL       string   `json:"url"`
	TLDs      []string `json:"tlds"`
	KeySealed []byte   `json:"key_sealed"`
}

// TLDRegistrarInput sets one; an empty secret keeps the saved one of the same name.
type TLDRegistrarInput struct {
	Name   string   `json:"name"`
	URL    string   `json:"url"`
	TLDs   []string `json:"tlds"`
	Secret string   `json:"secret"`
}

// TLDRegistrarView is what the admin sees: never the secret.
type TLDRegistrarView struct {
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	TLDs      []string `json:"tlds"`
	SecretSet bool     `json:"secret_set"`
}

const maxTLDRegistrars = 10

var tldRe = regexp.MustCompile(`^[a-z0-9-]{2,63}(\.[a-z0-9-]{2,63})?$`)

func tldRegistrarViews(rs []TLDRegistrar) []TLDRegistrarView {
	out := make([]TLDRegistrarView, 0, len(rs))
	for _, r := range rs {
		out = append(out, TLDRegistrarView{Name: r.Name, URL: r.URL, TLDs: r.TLDs, SecretSet: len(r.KeySealed) > 0})
	}
	return out
}

// setTLDRegistrars replaces the store's per-TLD registrars with these.
func (s *Service) setTLDRegistrars(st *stored, in []TLDRegistrarInput) error {
	if len(in) > maxTLDRegistrars {
		return bad("tld_registrars", "at most "+strconv.Itoa(maxTLDRegistrars))
	}
	old := map[string][]byte{}
	for _, r := range st.TLDRegistrars {
		old[r.Name] = r.KeySealed
	}
	out := make([]TLDRegistrar, 0, len(in))
	seen := map[string]bool{}
	for i, r := range in {
		f := fmt.Sprintf("tld_registrars[%d].", i)
		r.Name, r.URL, r.Secret = strings.TrimSpace(r.Name), strings.TrimSpace(r.URL), strings.TrimSpace(r.Secret)
		if !gatewayIDRe.MatchString(r.Name) || slices.ContainsFunc(out, func(o TLDRegistrar) bool { return o.Name == r.Name }) {
			return bad(f+"name", "2 to 20 lower-case letters, digits or dashes, starting with a letter, each name once")
		}
		if !gatewayURLOK(r.URL) {
			return bad(f+"url", "the bridge's https:// address (http:// only on this server: localhost or 127.0.0.1)")
		}
		tlds := make([]string, 0, len(r.TLDs))
		for _, t := range r.TLDs {
			t = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(t)), ".")
			if !tldRe.MatchString(t) || seen[t] {
				return bad(f+"tlds", "TLDs like com or co.uk, each given to one registrar only")
			}
			seen[t] = true
			tlds = append(tlds, t)
		}
		if len(tlds) == 0 {
			return bad(f+"tlds", "at least one TLD")
		}
		sealed := old[r.Name]
		if r.Secret != "" {
			if len(r.Secret) < 16 {
				return bad(f+"secret", "a shared secret of at least 16 characters")
			}
			sealed = s.box.Seal([]byte(r.Secret), []byte(registrarAD))
		}
		if len(sealed) == 0 {
			return bad(f+"secret", "the shared secret both sides sign with")
		}
		out = append(out, TLDRegistrar{Name: r.Name, URL: r.URL, TLDs: tlds, KeySealed: sealed})
	}
	st.TLDRegistrars = out
	return nil
}

func (s *Service) tldBridge(r TLDRegistrar) (Registrar, string, error) {
	key, err := s.box.Open(r.KeySealed, []byte(registrarAD))
	if err != nil {
		return nil, "", err
	}
	return &bridgeRegistrar{s: s, url: r.URL, secret: string(key)}, "bridge:" + r.Name, nil
}

// registrarFor is the registrar a domain is registered at when it is bought here now: the one for its TLD, else the main one.
func (s *Service) registrarFor(ctx context.Context, domain string) (Registrar, string, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return nil, "", err
	}
	if _, tld, err := registrable(domain); err == nil {
		for _, r := range st.TLDRegistrars {
			if slices.Contains(r.TLDs, tld) {
				return s.tldBridge(r)
			}
		}
	}
	return s.registrar(ctx)
}

// registrarNamed is the registrar a domain is recorded at, when it is still set here; nil otherwise.
func (s *Service) registrarNamed(ctx context.Context, name string) (Registrar, error) {
	if name == "" {
		return nil, nil
	}
	if n, ok := strings.CutPrefix(name, "bridge:"); ok {
		st, err := s.stored(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range st.TLDRegistrars {
			if r.Name == n {
				reg, _, err := s.tldBridge(r)
				return reg, err
			}
		}
		return nil, nil
	}
	reg, at, err := s.registrar(ctx)
	if err != nil || at != name {
		return nil, err
	}
	return reg, nil
}

// registrarNames are the names of every registrar set here, the main one first.
func (s *Service) registrarNames(ctx context.Context) ([]string, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	if st.Registrar != nil {
		out = append(out, st.Registrar.Kind)
	}
	for _, r := range st.TLDRegistrars {
		out = append(out, "bridge:"+r.Name)
	}
	return out, nil
}
