package infrastructure

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/platform/bitbucket"
)

var (
	bitbucketStableAuthorID = regexp.MustCompile(`(?i)^(\d+:[0-9a-f-]{36}|[0-9a-f]{24})$`)
	bitbucketAuthorAliasID  = regexp.MustCompile(`(?i)^\{[0-9a-f-]{36}\}$`)
)

// BitbucketAuthorSource reads the members of a Bitbucket workspace.
type BitbucketAuthorSource struct {
	client *bitbucket.Client
}

var _ domain.AuthorSource = (*BitbucketAuthorSource)(nil)

// NewBitbucketAuthorSource wraps the Bitbucket client. A nil client means no token is set.
func NewBitbucketAuthorSource(client *bitbucket.Client) *BitbucketAuthorSource {
	return &BitbucketAuthorSource{client: client}
}

// Members implements domain.AuthorSource.
func (source *BitbucketAuthorSource) Members(ctx context.Context, organization string) (domain.OrganizationMembers, error) {
	if source.client == nil {
		return domain.OrganizationMembers{}, noTokenError(organization)
	}
	workspaceMembers, err := source.client.ListWorkspaceMembers(ctx, organization)
	if err != nil {
		return domain.OrganizationMembers{}, bitbucketSourceError(organization, err)
	}
	return domain.OrganizationMembers{
		Authors:   authorsOf(workspaceMembers.Members),
		Truncated: workspaceMembers.Truncated,
	}, nil
}

// FindByID implements domain.AuthorSource.
func (source *BitbucketAuthorSource) FindByID(ctx context.Context, id string) (domain.Author, bool, error) {
	if source.client == nil {
		return domain.Author{}, false, noTokenError("")
	}
	member, err := source.client.GetUser(ctx, id)
	if err != nil {
		var apiErr *bitbucket.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
			return domain.Author{}, false, nil
		}
		return domain.Author{}, false, bitbucketSourceError("", err)
	}
	authors := authorsOf([]bitbucket.Member{member})
	if len(authors) == 0 {
		return domain.Author{}, false, nil
	}
	return authors[0], true, nil
}

// FindByNickname implements domain.AuthorSource. Bitbucket has no lookup by nickname.
func (*BitbucketAuthorSource) FindByNickname(context.Context, string) (domain.Author, bool, error) {
	return domain.Author{}, false, nil
}

// FindByEmail implements domain.AuthorSource.
func (source *BitbucketAuthorSource) FindByEmail(ctx context.Context, organization, email string) ([]domain.Author, error) {
	if source.client == nil {
		return nil, noTokenError(organization)
	}
	members, err := source.client.FindWorkspaceMembersByEmail(ctx, organization, email)
	if errors.Is(err, bitbucket.ErrInvalidEmail) {
		return nil, nil
	}
	if err != nil {
		return nil, bitbucketSourceError(organization, err)
	}
	if len(members) != 1 {
		return nil, nil
	}
	applied, err := source.filterApplied(ctx, organization)
	if err != nil || !applied {
		return nil, err
	}
	return authorsOf(members), nil
}

func (source *BitbucketAuthorSource) filterApplied(ctx context.Context, organization string) (bool, error) {
	members, err := source.client.FindWorkspaceMembersByEmail(ctx, organization, domain.EmailFilterCheckAddress)
	if err != nil {
		return false, bitbucketSourceError(organization, err)
	}
	return len(members) == 0, nil
}

// IDForm implements domain.AuthorSource.
func (*BitbucketAuthorSource) IDForm(value string) domain.AuthorIDForm {
	switch {
	case bitbucketStableAuthorID.MatchString(value):
		return domain.AuthorIDFormStable
	case bitbucketAuthorAliasID.MatchString(value):
		return domain.AuthorIDFormAlias
	default:
		return domain.AuthorIDFormNone
	}
}

func authorsOf(members []bitbucket.Member) []domain.Author {
	authors := make([]domain.Author, 0, len(members))
	for _, member := range members {
		if member.AccountID == "" {
			continue
		}
		authors = append(authors, domain.Author{ID: member.AccountID, Nickname: member.Nickname, Name: member.DisplayName})
	}
	return authors
}

func noTokenError(organization string) *domain.AuthorSourceError {
	return &domain.AuthorSourceError{Organization: organization, Reason: domain.AuthorSourceFailureNoToken}
}

func bitbucketSourceError(organization string, err error) *domain.AuthorSourceError {
	var apiErr *bitbucket.APIError
	if !errors.As(err, &apiErr) {
		return &domain.AuthorSourceError{Organization: organization, Reason: domain.AuthorSourceFailureRequestFailed}
	}
	reason := domain.AuthorSourceFailureRequestFailed
	switch apiErr.Status {
	case http.StatusUnauthorized:
		reason = domain.AuthorSourceFailureUnauthorized
	case http.StatusForbidden:
		reason = domain.AuthorSourceFailureForbidden
	case http.StatusNotFound:
		reason = domain.AuthorSourceFailureNotFound
	}
	return &domain.AuthorSourceError{Organization: organization, Reason: reason, Status: apiErr.Status}
}
