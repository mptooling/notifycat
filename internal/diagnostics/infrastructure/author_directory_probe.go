package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	diagnosticsdomain "github.com/mptooling/notifycat/internal/diagnostics/domain"
	"github.com/mptooling/notifycat/internal/platform/bitbucket"
	validationdomain "github.com/mptooling/notifycat/internal/validation/domain"
)

// BitbucketAuthorDirectoryProbe reads the first members page of each workspace
// with the configured token.
type BitbucketAuthorDirectoryProbe struct {
	client     *bitbucket.Client
	workspaces []string
}

var _ diagnosticsdomain.AuthorDirectoryProbe = (*BitbucketAuthorDirectoryProbe)(nil)

// NewBitbucketAuthorDirectoryProbe returns a probe for the workspaces.
func NewBitbucketAuthorDirectoryProbe(client *bitbucket.Client, workspaces []string) *BitbucketAuthorDirectoryProbe {
	return &BitbucketAuthorDirectoryProbe{client: client, workspaces: workspaces}
}

// Check implements diagnosticsdomain.AuthorDirectoryProbe. A detail carries the
// workspace, a reason word and the status only, never the response body.
func (probe *BitbucketAuthorDirectoryProbe) Check(ctx context.Context) validationdomain.CheckResult {
	if len(probe.workspaces) == 0 {
		return authorDirectoryResult(validationdomain.StatusSkip, diagnosticsdomain.AuthorDirectoryNoWorkspaces)
	}
	var failures []string
	for _, workspace := range probe.workspaces {
		if err := probe.client.ReadWorkspaceMembersPage(ctx, workspace); err != nil {
			failures = append(failures, describeWorkspaceFailure(workspace, err))
		}
	}
	if len(failures) == 0 {
		return authorDirectoryResult(validationdomain.StatusOK, fmt.Sprintf(diagnosticsdomain.AuthorDirectoryReadableFormat, len(probe.workspaces)))
	}
	return authorDirectoryResult(validationdomain.StatusWarn, strings.Join(failures, ", "))
}

func describeWorkspaceFailure(workspace string, err error) string {
	var apiErr *bitbucket.APIError
	if !errors.As(err, &apiErr) {
		return fmt.Sprintf("%s: %s", workspace, diagnosticsdomain.AuthorReasonRequestFailed)
	}
	return fmt.Sprintf("%s: %s (%d)", workspace, reasonOfStatus(apiErr.Status), apiErr.Status)
}

func reasonOfStatus(status int) string {
	switch status {
	case http.StatusUnauthorized:
		return diagnosticsdomain.AuthorReasonUnauthorized
	case http.StatusForbidden:
		return diagnosticsdomain.AuthorReasonForbidden
	case http.StatusNotFound:
		return diagnosticsdomain.AuthorReasonNotFound
	default:
		return diagnosticsdomain.AuthorReasonRequestFailed
	}
}

// SkippedAuthorDirectoryProbe reports that the check cannot run.
type SkippedAuthorDirectoryProbe struct {
	detail string
}

var _ diagnosticsdomain.AuthorDirectoryProbe = (*SkippedAuthorDirectoryProbe)(nil)

// NewSkippedAuthorDirectoryProbe returns a probe that always reports SKIP with the detail.
func NewSkippedAuthorDirectoryProbe(detail string) *SkippedAuthorDirectoryProbe {
	return &SkippedAuthorDirectoryProbe{detail: detail}
}

// Check implements diagnosticsdomain.AuthorDirectoryProbe.
func (probe *SkippedAuthorDirectoryProbe) Check(context.Context) validationdomain.CheckResult {
	return authorDirectoryResult(validationdomain.StatusSkip, probe.detail)
}

func authorDirectoryResult(status validationdomain.Status, detail string) validationdomain.CheckResult {
	return validationdomain.CheckResult{Name: diagnosticsdomain.AuthorDirectoryCheck, Status: status, Detail: detail}
}
