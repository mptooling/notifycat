package infrastructure

import (
	"context"
	"regexp"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

var githubAuthorID = regexp.MustCompile(`^\d+$`)

// GitHubAuthorSource is the placeholder author source for GitHub. It reads nothing yet.
type GitHubAuthorSource struct{}

var _ domain.AuthorSource = (*GitHubAuthorSource)(nil)

// NewGitHubAuthorSource returns the placeholder source.
func NewGitHubAuthorSource() *GitHubAuthorSource { return &GitHubAuthorSource{} }

// Members implements domain.AuthorSource.
func (*GitHubAuthorSource) Members(_ context.Context, organization string) (domain.OrganizationMembers, error) {
	return domain.OrganizationMembers{}, notSupportedError(organization)
}

// FindByID implements domain.AuthorSource.
func (*GitHubAuthorSource) FindByID(_ context.Context, _ string) (domain.Author, bool, error) {
	return domain.Author{}, false, notSupportedError("")
}

// FindByNickname implements domain.AuthorSource.
func (*GitHubAuthorSource) FindByNickname(context.Context, string) (domain.Author, bool, error) {
	return domain.Author{}, false, notSupportedError("")
}

// FindByEmail implements domain.AuthorSource.
func (*GitHubAuthorSource) FindByEmail(_ context.Context, organization, _ string) ([]domain.Author, error) {
	return nil, notSupportedError(organization)
}

// IDForm implements domain.AuthorSource.
func (*GitHubAuthorSource) IDForm(value string) domain.AuthorIDForm {
	if githubAuthorID.MatchString(value) {
		return domain.AuthorIDFormStable
	}
	return domain.AuthorIDFormNone
}

func notSupportedError(organization string) *domain.AuthorSourceError {
	return &domain.AuthorSourceError{Organization: organization, Reason: domain.AuthorSourceFailureNotSupported}
}
