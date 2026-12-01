package agentrpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// DNSSECKeys implements agentv1.AgentServiceServer.
func (s *Server) DNSSECKeys(ctx context.Context, req *agentv1.DNSSECKeysRequest) (*agentv1.DNSSECKeysResponse, error) {
	ks, err := s.DNS.DNSSECKeys(ctx, req.GetZone())
	if err != nil {
		return nil, s.toStatus(err)
	}
	out := &agentv1.DNSSECKeysResponse{}
	for _, k := range ks {
		out.Keys = append(out.Keys, &agentv1.DNSSECKey{Id: int32(k.ID), Type: k.Type, Active: k.Active, Algorithm: k.Algorithm, Dnskey: k.DNSKey, Ds: k.DS}) //nolint:gosec // G115: small ids
	}
	return out, nil
}

// DNSSECKeys implements Client: a key once the zone was applied signed.
func (f *Fake) DNSSECKeys(_ context.Context, req *agentv1.DNSSECKeysRequest, _ ...grpc.CallOption) (*agentv1.DNSSECKeysResponse, error) {
	f.zones.mu.Lock()
	defer f.zones.mu.Unlock()
	if z, ok := f.zones.zones[req.GetZone()]; !ok || !z.DNSSEC {
		return &agentv1.DNSSECKeysResponse{}, nil
	}
	return &agentv1.DNSSECKeysResponse{Keys: []*agentv1.DNSSECKey{{
		Id: 1, Type: "csk", Active: true, Algorithm: "ECDSAP256SHA256", Dnskey: "257 3 13 AAAA",
		Ds: []string{req.GetZone() + ". IN DS 12345 13 2 deadbeef"},
	}}}, nil
}
