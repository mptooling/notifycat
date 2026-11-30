package infrastructure_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	diagnosticsinfra "github.com/mptooling/notifycat/internal/diagnostics/infrastructure"
	"github.com/mptooling/notifycat/internal/platform/bitbucket"
	validationdomain "github.com/mptooling/notifycat/internal/validation/domain"
)

const secretBodyText = "private-workspace-detail"

func membersServer(t *testing.T, statusByWorkspace map[string]int) *bitbucket.Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		workspace := strings.Split(request.URL.Path, "/")[2]
		status, known := statusByWorkspace[workspace]
		if !known {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = w.Write([]byte(`{"error":{"message":"` + secretBodyText + `"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"values":[{"user":{"account_id":"557058:abc","nickname":"alice"}}]}`))
	}))
	t.Cleanup(server.Close)
	return bitbucket.NewClient(&http.Client{Timeout: 5 * time.Second}, "token", "", bitbucket.WithBaseURL(server.URL))
}

func TestBitbucketAuthorDirectoryProbe_AllReadableIsOK(t *testing.T) {
	client := membersServer(t, map[string]int{"acme": http.StatusOK, "beta": http.StatusOK})
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme", "beta"})

	result := probe.Check(context.Background())

	assert.Equal(t, "author directory", result.Name)
	assert.Equal(t, validationdomain.StatusOK, result.Status)
	assert.Equal(t, "2 workspaces readable", result.Detail)
}

func TestBitbucketAuthorDirectoryProbe_OneForbiddenIsWarn(t *testing.T) {
	client := membersServer(t, map[string]int{"acme": http.StatusOK, "beta": http.StatusForbidden})
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme", "beta"})

	result := probe.Check(context.Background())

	assert.Equal(t, validationdomain.StatusWarn, result.Status)
	assert.Equal(t, "beta: forbidden (403)", result.Detail, "only the failed workspace is named, with no response body")
	assert.NotContains(t, result.Detail, secretBodyText)
}

func TestBitbucketAuthorDirectoryProbe_EveryFailedWorkspaceIsNamedInOrder(t *testing.T) {
	client := membersServer(t, map[string]int{"acme": http.StatusUnauthorized, "beta": http.StatusOK})
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme", "beta", "gamma"})

	result := probe.Check(context.Background())

	assert.Equal(t, "acme: unauthorized (401), gamma: not_found (404)", result.Detail)
}

func TestBitbucketAuthorDirectoryProbe_NeverFails(t *testing.T) {
	testCases := []struct {
		name       string
		status     int
		wantDetail string
	}{
		{name: "unauthorized", status: http.StatusUnauthorized, wantDetail: "acme: unauthorized (401)"},
		{name: "forbidden", status: http.StatusForbidden, wantDetail: "acme: forbidden (403)"},
		{name: "not found", status: http.StatusNotFound, wantDetail: "acme: not_found (404)"},
		{name: "server error", status: http.StatusInternalServerError, wantDetail: "acme: request_failed (500)"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			client := membersServer(t, map[string]int{"acme": testCase.status})
			probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme"})

			result := probe.Check(context.Background())

			assert.Equal(t, validationdomain.StatusWarn, result.Status, "an unreadable directory limits the feature but never blocks the server")
			assert.Equal(t, testCase.wantDetail, result.Detail)
			assert.NotContains(t, result.Detail, secretBodyText)
		})
	}
}

func TestBitbucketAuthorDirectoryProbe_UnreachableHostIsWarnWithoutStatus(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	baseURL := server.URL
	server.Close()
	client := bitbucket.NewClient(&http.Client{Timeout: time.Second}, "token", "", bitbucket.WithBaseURL(baseURL))
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme"})

	result := probe.Check(context.Background())

	require.Equal(t, validationdomain.StatusWarn, result.Status)
	assert.Equal(t, "acme: request_failed", result.Detail, "a failed connection has no status and the error text stays out")
}

func TestSkippedAuthorDirectoryProbe_IsSkip(t *testing.T) {
	probe := diagnosticsinfra.NewSkippedAuthorDirectoryProbe("BITBUCKET_TOKEN not set")

	result := probe.Check(context.Background())

	assert.Equal(t, validationdomain.CheckResult{Name: "author directory", Status: validationdomain.StatusSkip, Detail: "BITBUCKET_TOKEN not set"}, result)
}

func TestBitbucketAuthorDirectoryProbe_ReadsOnlyTheFirstMembersPage(t *testing.T) {
	var requests atomic.Int32
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"values":[{"user":{"account_id":"557058:abc"}}],"next":"` + serverURL + request.URL.Path + `?page=2"}`))
	}))
	t.Cleanup(server.Close)
	serverURL = server.URL
	client := bitbucket.NewClient(&http.Client{Timeout: 5 * time.Second}, "token", "", bitbucket.WithBaseURL(server.URL))
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, []string{"acme", "beta"})

	result := probe.Check(context.Background())

	assert.Equal(t, validationdomain.StatusOK, result.Status)
	assert.Equal(t, int32(2), requests.Load(), "one page for each workspace proves access")
}

func TestBitbucketAuthorDirectoryProbe_NoWorkspacesIsSkip(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	t.Cleanup(server.Close)
	client := bitbucket.NewClient(&http.Client{Timeout: 5 * time.Second}, "token", "", bitbucket.WithBaseURL(server.URL))
	probe := diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client, nil)

	result := probe.Check(context.Background())

	assert.Equal(t, validationdomain.CheckResult{Name: "author directory", Status: validationdomain.StatusSkip, Detail: "no mapped workspaces"}, result)
	assert.Zero(t, requests.Load())
}
