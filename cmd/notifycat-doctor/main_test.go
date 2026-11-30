package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	diagnosticsinfra "github.com/mptooling/notifycat/internal/diagnostics/infrastructure"
	"github.com/mptooling/notifycat/internal/kernel"
	"github.com/mptooling/notifycat/internal/platform/config"
	routingdomain "github.com/mptooling/notifycat/internal/routing/domain"
	validationdomain "github.com/mptooling/notifycat/internal/validation/domain"
)

func TestBuildAuthorProbe_AgentAPIOffHasNoProbe(t *testing.T) {
	cfg := config.Config{GitProvider: kernel.ProviderBitbucket, BitbucketToken: config.Secret("token")}

	probe := buildAuthorProbe(cfg, nil)

	assert.Nil(t, probe, "the agent API is off, so the doctor has no probe and no section")
}

func TestBuildAuthorProbe_Skips(t *testing.T) {
	testCases := []struct {
		name       string
		cfg        config.Config
		wantDetail string
	}{
		{
			name:       "bitbucket without a token",
			cfg:        config.Config{AgentAPIEnabled: true, GitProvider: kernel.ProviderBitbucket},
			wantDetail: "BITBUCKET_TOKEN not set",
		},
		{
			name:       "github",
			cfg:        config.Config{AgentAPIEnabled: true, GitProvider: kernel.ProviderGitHub, GitHubToken: config.Secret("token")},
			wantDetail: "not supported for GitHub yet",
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			probe := buildAuthorProbe(testCase.cfg, nil)

			require.NotNil(t, probe)
			result := probe.Check(context.Background())
			assert.Equal(t, validationdomain.StatusSkip, result.Status)
			assert.Equal(t, testCase.wantDetail, result.Detail)
		})
	}
}

func TestBuildAuthorProbe_BitbucketWithATokenProbesTheWorkspaces(t *testing.T) {
	cfg := config.Config{AgentAPIEnabled: true, GitProvider: kernel.ProviderBitbucket, BitbucketToken: config.Secret("token")}

	probe := buildAuthorProbe(cfg, nil)

	assert.IsType(t, &diagnosticsinfra.BitbucketAuthorDirectoryProbe{}, probe)
}

func TestWorkspacesOf_LowerCaseAndUnique(t *testing.T) {
	entries := []routingdomain.Entry{
		{Org: "Acme", Repo: "api"},
		{Org: "acme", Repo: "web"},
		{Org: "Beta", Wildcard: true},
	}

	workspaces := workspacesOf(entries)

	assert.Equal(t, []string{"acme", "beta"}, workspaces)
}
