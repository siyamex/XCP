package serversettings

import (
	"context"

	"github.com/siyamex/XCP/internal/agent"
	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
	"github.com/siyamex/XCP/internal/auth"
)

// RootKey is one of root's SSH keys (ADM-SRV-07).
type RootKey struct {
	Type        string `json:"type"`
	Comment     string `json:"comment"`
	Fingerprint string `json:"fingerprint"`
	Options     bool   `json:"options"`
}

// RootKeys lists root's SSH keys.
func (s *Service) RootKeys(ctx context.Context, p *auth.Principal) ([]RootKey, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	res, err := s.agent.RootKeysList(ctx, &agentv1.RootKeysListRequest{})
	if err != nil {
		return nil, agentErr(err)
	}
	out := []RootKey{}
	for _, k := range res.GetKeys() {
		out = append(out, RootKey{Type: k.GetType(), Comment: k.GetComment(), Fingerprint: k.GetFingerprint(), Options: k.GetOptions()})
	}
	return out, nil
}

// AddRootKey adds a public key to root's authorized_keys. The caller
// checks that the admin confirmed their password.
func (s *Service) AddRootKey(ctx context.Context, c auth.Client, p *auth.Principal, key string) ([]RootKey, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if _, _, err := agent.CleanSSHKey(key); err != nil {
		return nil, badField("key", err.Error())
	}
	res, err := s.agent.RootKeyAdd(ctx, &agentv1.RootKeyAddRequest{Key: key})
	if err != nil {
		return nil, agentErr(err)
	}
	if res.GetAdded() {
		_ = s.audit.Record(ctx, event(c, p, "server.root_key_add", "root", map[string]any{"fingerprint": res.GetFingerprint()}))
	}
	return s.RootKeys(ctx, p)
}

// RemoveRootKey removes one of root's keys by its fingerprint.
func (s *Service) RemoveRootKey(ctx context.Context, c auth.Client, p *auth.Principal, fingerprint string) ([]RootKey, error) {
	if err := admin(p); err != nil {
		return nil, err
	}
	if _, err := s.agent.RootKeyRemove(ctx, &agentv1.RootKeyRemoveRequest{Fingerprint: fingerprint}); err != nil {
		return nil, agentErr(err)
	}
	_ = s.audit.Record(ctx, event(c, p, "server.root_key_remove", "root", map[string]any{"fingerprint": fingerprint}))
	return s.RootKeys(ctx, p)
}

// SetRootPassword sets root's password. It is not stored or logged.
func (s *Service) SetRootPassword(ctx context.Context, c auth.Client, p *auth.Principal, password string) error {
	if err := admin(p); err != nil {
		return err
	}
	if err := agent.CheckRootPassword(password); err != nil {
		return badField("password", err.Error())
	}
	if _, err := s.agent.RootPasswordSet(ctx, &agentv1.RootPasswordSetRequest{Password: password}); err != nil {
		return agentErr(err)
	}
	return s.audit.Record(ctx, event(c, p, "server.root_password", "root", nil))
}
