package agentrpc

import (
	"context"

	"google.golang.org/grpc"

	"github.com/siyamex/XCP/internal/agentrpc/agentv1"
)

// PHPExtensionList implements agentv1.AgentServiceServer.
func (s *Server) PHPExtensionList(_ context.Context, _ *agentv1.PHPExtensionListRequest) (*agentv1.PHPExtensionListResponse, error) {
	out := &agentv1.PHPExtensionListResponse{}
	for _, v := range s.Web.PHPExtensions() {
		out.Versions = append(out.Versions, &agentv1.PHPExtensionSet{Version: v.Version, Enabled: v.Enabled, Available: v.Available})
	}
	return out, nil
}

// PHPExtensionList implements Client: PHP 8.3 with a few extensions.
func (f *Fake) PHPExtensionList(context.Context, *agentv1.PHPExtensionListRequest, ...grpc.CallOption) (*agentv1.PHPExtensionListResponse, error) {
	return &agentv1.PHPExtensionListResponse{Versions: []*agentv1.PHPExtensionSet{
		{Version: "8.3", Enabled: []string{"calendar", "curl", "exif", "gd", "mbstring", "mysqli", "opcache", "xml", "zip"}, Available: []string{"imagick", "redis"}},
	}}, nil
}
