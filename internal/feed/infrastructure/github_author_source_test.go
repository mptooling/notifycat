package infrastructure_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
)

func TestGitHubAuthorSource_IsNotSupportedAndAcceptsNumericIDs(t *testing.T) {
	source := infrastructure.NewGitHubAuthorSource()

	_, membersErr := source.Members(context.Background(), "acme")
	_, _, findByIDErr := source.FindByID(context.Background(), "12345")
	_, findByEmailErr := source.FindByEmail(context.Background(), "acme", "alice@example.com")
	_, _, findByNicknameErr := source.FindByNickname(context.Background(), "alice")

	testCases := []struct {
		name             string
		err              error
		wantOrganization string
	}{
		{"Members", membersErr, "acme"},
		{"FindByID", findByIDErr, ""},
		{"FindByEmail", findByEmailErr, "acme"},
		{"FindByNickname", findByNicknameErr, ""},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var sourceErr *domain.AuthorSourceError
			require.ErrorAs(t, testCase.err, &sourceErr)
			assert.Equal(t, domain.AuthorSourceFailureNotSupported, sourceErr.Reason)
			assert.Zero(t, sourceErr.Status)
			assert.Equal(t, testCase.wantOrganization, sourceErr.Organization)
		})
	}
}

func TestGitHubAuthorSource_IDForm(t *testing.T) {
	testCases := []struct {
		name  string
		value string
		want  domain.AuthorIDForm
	}{
		{"digits", "12345", domain.AuthorIDFormStable},
		{"login", "alice", domain.AuthorIDFormNone},
		{"digits with a letter", "123a", domain.AuthorIDFormNone},
		{"digits with a trailing newline", "123\n", domain.AuthorIDFormNone},
		{"empty", "", domain.AuthorIDFormNone},
		{"braced uuid", "{6a1b2c3d-1111-4222-8333-444455556666}", domain.AuthorIDFormNone},
	}

	source := infrastructure.NewGitHubAuthorSource()
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			got := source.IDForm(testCase.value)

			assert.Equal(t, testCase.want, got)
		})
	}
}
