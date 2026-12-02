package tnf_test

import (
	"context"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/tnf"
	"github.com/stretchr/testify/suite"
)

type staticResourceRequest struct{}

func (staticResourceRequest) GetURI() string {
	return "tnf://domain-knowledge/fencing"
}

type MCPResourcesSuite struct {
	suite.Suite
	resources []api.ServerResource
}

func (s *MCPResourcesSuite) SetupSuite() {
	s.resources = (&tnf.Toolset{}).GetResources(context.Background(), api.ToolsetContext{})
	s.Require().Len(s.resources, 1)
}

func (s *MCPResourcesSuite) TestResourceMetadata() {
	r := s.resources[0]
	s.Equal("tnf://domain-knowledge/fencing", r.Resource.URI)
	s.Equal("tnf-fencing-domain-knowledge", r.Resource.Name)
	s.Equal("text/markdown", r.Resource.MIMEType)
	s.NotNil(r.Handler)
}

func (s *MCPResourcesSuite) TestFencingDomainKnowledgeContent() {
	content, err := s.resources[0].Handler(api.ResourceHandlerParams{Request: staticResourceRequest{}})
	s.Require().NoError(err)
	s.Require().NotNil(content)
	s.NotEmpty(content.Text)

	s.Contains(content.Text, "Split-Brain Risk Assessment")
	s.Contains(content.Text, "STONITH")
	s.Contains(content.Text, "quorum")
	s.Contains(content.Text, "fence_ipmilan")
	s.Contains(content.Text, "Recovery")
	s.Contains(content.Text, "pcs property set stonith-enabled=true")
}

func TestMCPResources(t *testing.T) {
	suite.Run(t, new(MCPResourcesSuite))
}
