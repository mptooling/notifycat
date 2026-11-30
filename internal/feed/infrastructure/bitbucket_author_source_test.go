package infrastructure_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
	"github.com/mptooling/notifycat/internal/platform/bitbucket"
)

const (
	aliceAccountID   = "557058:6a1b2c3d-1111-4222-8333-444455556666"
	aliceUUID        = "{6a1b2c3d-1111-4222-8333-444455556666}"
	aliceMemberEntry = `{"user":{"account_id":"` + aliceAccountID + `","uuid":"` + aliceUUID + `","nickname":"alice","display_name":"Alice A"}}`
	secretBodyJSON   = `{"error":{"message":"secret-body"}}`
)

func newBitbucketSource(t *testing.T, handler http.HandlerFunc) (*infrastructure.BitbucketAuthorSource, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))
	return infrastructure.NewBitbucketAuthorSource(client), &requests
}

func statusHandler(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, secretBodyJSON)
	}
}

func TestBitbucketAuthorSource_IDForm(t *testing.T) {
	testCases := []struct {
		name  string
		value string
		want  domain.AuthorIDForm
	}{
		{"account id with a 36 character uuid", aliceAccountID, domain.AuthorIDFormStable},
		{"account id in upper case", "557058:6A1B2C3D-1111-4222-8333-444455556666", domain.AuthorIDFormStable},
		{"24 hex characters", "5b10ac8d82e05b22cc7d4ef5", domain.AuthorIDFormStable},
		{"24 hex characters in upper case", "5B10AC8D82E05B22CC7D4EF5", domain.AuthorIDFormStable},
		{"braced uuid", aliceUUID, domain.AuthorIDFormAlias},
		{"braced uuid in upper case", "{6A1B2C3D-1111-4222-8333-444455556666}", domain.AuthorIDFormAlias},
		{"nickname", "alice", domain.AuthorIDFormNone},
		{"email", "alice@example.com", domain.AuthorIDFormNone},
		{"account id prefix without a uuid", "557058:", domain.AuthorIDFormNone},
		{"bare uuid without braces", "6a1b2c3d-1111-4222-8333-444455556666", domain.AuthorIDFormNone},
		{"23 hex characters", "5b10ac8d82e05b22cc7d4ef", domain.AuthorIDFormNone},
		{"25 hex characters", "5b10ac8d82e05b22cc7d4ef59", domain.AuthorIDFormNone},
		{"uuid with a trailing newline", aliceAccountID + "\n", domain.AuthorIDFormNone},
		{"empty", "", domain.AuthorIDFormNone},
	}

	source := infrastructure.NewBitbucketAuthorSource(nil)
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			got := source.IDForm(testCase.value)

			assert.Equal(t, testCase.want, got)
		})
	}
}

func TestBitbucketAuthorSource_MembersMapsFields(t *testing.T) {
	source, _ := newBitbucketSource(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/workspaces/acme/members", r.URL.Path, "the organization is the workspace")
		_, _ = io.WriteString(w, `{"values":[`+aliceMemberEntry+`]}`)
	})

	got, err := source.Members(context.Background(), "acme")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{{ID: aliceAccountID, Nickname: "alice", Name: "Alice A"}}, got.Authors,
		"the ID is the account_id, not the uuid")
	assert.False(t, got.Truncated)
}

func TestBitbucketAuthorSource_MembersKeepsTruncated(t *testing.T) {
	var baseURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"values":[`+aliceMemberEntry+`],"next":"`+baseURL+r.URL.Path+`?page=next"}`)
	}))
	defer server.Close()
	baseURL = server.URL
	source := infrastructure.NewBitbucketAuthorSource(
		bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL)))

	got, err := source.Members(context.Background(), "acme")

	require.NoError(t, err)
	assert.True(t, got.Truncated, "the page cap cut the list")
	assert.Len(t, got.Authors, bitbucket.MaxMemberPages)
}

func TestBitbucketAuthorSource_StatusMapping(t *testing.T) {
	testCases := []struct {
		status     int
		wantReason domain.AuthorSourceFailure
	}{
		{http.StatusUnauthorized, domain.AuthorSourceFailureUnauthorized},
		{http.StatusForbidden, domain.AuthorSourceFailureForbidden},
		{http.StatusNotFound, domain.AuthorSourceFailureNotFound},
		{http.StatusInternalServerError, domain.AuthorSourceFailureRequestFailed},
	}

	for _, testCase := range testCases {
		t.Run(strconv.Itoa(testCase.status), func(t *testing.T) {
			source, _ := newBitbucketSource(t, statusHandler(testCase.status))

			_, err := source.Members(context.Background(), "acme")

			var sourceErr *domain.AuthorSourceError
			require.ErrorAs(t, err, &sourceErr)
			assert.Equal(t, testCase.wantReason, sourceErr.Reason)
			assert.Equal(t, testCase.status, sourceErr.Status)
			assert.Equal(t, "acme", sourceErr.Organization)
			assert.NotContains(t, err.Error(), "secret-body", "the response body never reaches the error")
			assert.Contains(t, err.Error(), "acme")
			assert.Contains(t, err.Error(), string(testCase.wantReason))
			assert.Contains(t, err.Error(), strconv.Itoa(testCase.status))
		})
	}
}

func TestBitbucketAuthorSource_StatusMappingOfFindByEmail(t *testing.T) {
	source, _ := newBitbucketSource(t, statusHandler(http.StatusForbidden))

	_, err := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	var sourceErr *domain.AuthorSourceError
	require.ErrorAs(t, err, &sourceErr)
	assert.Equal(t, domain.AuthorSourceFailureForbidden, sourceErr.Reason)
	assert.Equal(t, http.StatusForbidden, sourceErr.Status)
	assert.Equal(t, "acme", sourceErr.Organization)
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestBitbucketAuthorSource_StatusMappingOfFindByID(t *testing.T) {
	source, _ := newBitbucketSource(t, statusHandler(http.StatusForbidden))

	_, found, err := source.FindByID(context.Background(), aliceAccountID)

	var sourceErr *domain.AuthorSourceError
	require.ErrorAs(t, err, &sourceErr)
	assert.False(t, found)
	assert.Equal(t, domain.AuthorSourceFailureForbidden, sourceErr.Reason)
	assert.Equal(t, http.StatusForbidden, sourceErr.Status)
	assert.Empty(t, sourceErr.Organization, "an author lookup has no organization")
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestBitbucketAuthorSource_NetworkErrorIsRequestFailedWithStatusZero(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	client := bitbucket.NewClient(server.Client(), "tok", "", bitbucket.WithBaseURL(server.URL))
	server.Close()
	source := infrastructure.NewBitbucketAuthorSource(client)

	_, err := source.Members(context.Background(), "acme")

	var sourceErr *domain.AuthorSourceError
	require.ErrorAs(t, err, &sourceErr)
	assert.Equal(t, domain.AuthorSourceFailureRequestFailed, sourceErr.Reason)
	assert.Zero(t, sourceErr.Status)
	assert.NotContains(t, err.Error(), server.URL, "no transport text reaches the error")
}

func TestBitbucketAuthorSource_FindByAliasReturnsTheAccountID(t *testing.T) {
	source, _ := newBitbucketSource(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/users/"+url.PathEscape(aliceUUID), r.URL.EscapedPath(), "the lookup uses the typed alias")
		_, _ = io.WriteString(w, `{"account_id":"`+aliceAccountID+`","uuid":"`+aliceUUID+`","nickname":"alice","display_name":"Alice A"}`)
	})

	got, found, err := source.FindByID(context.Background(), aliceUUID)

	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, domain.Author{ID: aliceAccountID, Nickname: "alice", Name: "Alice A"}, got,
		"the stored ID is the account_id, never the uuid")
}

func TestBitbucketAuthorSource_FindByIDNotFound(t *testing.T) {
	source, _ := newBitbucketSource(t, statusHandler(http.StatusNotFound))

	got, found, err := source.FindByID(context.Background(), aliceAccountID)

	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, domain.Author{}, got)
}

func TestBitbucketAuthorSource_SkipsMembersWithoutAnAccountID(t *testing.T) {
	t.Run("Members", func(t *testing.T) {
		source, _ := newBitbucketSource(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"values":[{"user":{"uuid":"{7c2d}","nickname":"ghost","display_name":"Ghost"}},`+aliceMemberEntry+`]}`)
		})

		got, err := source.Members(context.Background(), "acme")

		require.NoError(t, err)
		assert.Equal(t, []domain.Author{{ID: aliceAccountID, Nickname: "alice", Name: "Alice A"}}, got.Authors)
	})

	t.Run("FindByID", func(t *testing.T) {
		source, _ := newBitbucketSource(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{}`)
		})

		got, found, err := source.FindByID(context.Background(), aliceUUID)

		require.NoError(t, err)
		assert.False(t, found, "an account without an account_id is no author")
		assert.Equal(t, domain.Author{}, got)
	})

	t.Run("FindByEmail", func(t *testing.T) {
		source, _ := newBitbucketSource(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"values":[{"user":{"uuid":"{7c2d}","nickname":"ghost"}}]}`)
		})

		got, err := source.FindByEmail(context.Background(), "acme", "ghost@example.com")

		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func emailFilterHandler(t *testing.T, answers map[string]http.HandlerFunc) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/workspaces/acme/members", r.URL.Path)
		answer, known := answers[r.URL.Query().Get("q")]
		if !assert.True(t, known, "an unexpected filter") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		answer(w, r)
	}
}

func membersBody(entries string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[`+entries+`]}`)
	}
}

const (
	aliceEmailFilter = `user.email IN ("alice@example.com")`
	checkEmailFilter = `user.email IN ("` + domain.EmailFilterCheckAddress + `")`
)

func TestBitbucketAuthorSource_FindByEmailWithAnAppliedFilterAcceptsTheMember(t *testing.T) {
	source, requests := newBitbucketSource(t, emailFilterHandler(t, map[string]http.HandlerFunc{
		aliceEmailFilter: membersBody(aliceMemberEntry),
		checkEmailFilter: membersBody(""),
	}))

	got, err := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{{ID: aliceAccountID, Nickname: "alice", Name: "Alice A"}}, got)
	assert.Equal(t, int32(2), requests.Load(), "one call for the email and one to prove the filter")
}

func TestBitbucketAuthorSource_FindByEmailInAOneMemberWorkspaceWithAnIgnoredFilterIsNoMatch(t *testing.T) {
	source, requests := newBitbucketSource(t, emailFilterHandler(t, map[string]http.HandlerFunc{
		aliceEmailFilter: membersBody(aliceMemberEntry),
		checkEmailFilter: membersBody(aliceMemberEntry),
	}))

	got, err := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	require.NoError(t, err)
	assert.Empty(t, got, "a filter that also matches an address that cannot exist was not applied")
	assert.Equal(t, int32(2), requests.Load())
}

func TestBitbucketAuthorSource_FindByEmailWhenTheFilterCheckFailsIsAnError(t *testing.T) {
	source, _ := newBitbucketSource(t, emailFilterHandler(t, map[string]http.HandlerFunc{
		aliceEmailFilter: membersBody(aliceMemberEntry),
		checkEmailFilter: statusHandler(http.StatusInternalServerError),
	}))

	got, err := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	var sourceErr *domain.AuthorSourceError
	require.ErrorAs(t, err, &sourceErr)
	assert.Equal(t, domain.AuthorSourceFailureRequestFailed, sourceErr.Reason)
	assert.Equal(t, http.StatusInternalServerError, sourceErr.Status)
	assert.Empty(t, got)
	assert.NotContains(t, err.Error(), domain.EmailFilterCheckAddress)
	assert.NotContains(t, err.Error(), "secret-body")
}

func TestBitbucketAuthorSource_FindByEmailWithNoMemberIsNoMatch(t *testing.T) {
	source, _ := newBitbucketSource(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[]}`)
	})

	got, err := source.FindByEmail(context.Background(), "acme", "nobody@example.com")

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestBitbucketAuthorSource_FindByEmailWithMoreThanOneMemberIsNoMatch(t *testing.T) {
	source, _ := newBitbucketSource(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[`+aliceMemberEntry+`,{"user":{"account_id":"557058:bbbb","nickname":"bob","display_name":"Bob B"}}]}`)
	})

	got, err := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	require.NoError(t, err)
	assert.Empty(t, got, "an unfiltered page cannot say who owns the email")
}

func TestBitbucketAuthorSource_FindByEmailWithAQueryCharacterIsNoMatchWithoutARequest(t *testing.T) {
	source, requests := newBitbucketSource(t, statusHandler(http.StatusInternalServerError))

	got, err := source.FindByEmail(context.Background(), "acme", `a"b@example.com`)

	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Zero(t, requests.Load(), "the refusal happens before the call")
}

func TestBitbucketAuthorSource_WithoutClientIsNoToken(t *testing.T) {
	source := infrastructure.NewBitbucketAuthorSource(nil)

	_, membersErr := source.Members(context.Background(), "acme")
	_, _, findByIDErr := source.FindByID(context.Background(), aliceAccountID)
	_, findByEmailErr := source.FindByEmail(context.Background(), "acme", "alice@example.com")

	testCases := []struct {
		name             string
		err              error
		wantOrganization string
	}{
		{"Members", membersErr, "acme"},
		{"FindByID", findByIDErr, ""},
		{"FindByEmail", findByEmailErr, "acme"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var sourceErr *domain.AuthorSourceError
			require.ErrorAs(t, testCase.err, &sourceErr)
			assert.Equal(t, domain.AuthorSourceFailureNoToken, sourceErr.Reason)
			assert.Zero(t, sourceErr.Status)
			assert.Equal(t, testCase.wantOrganization, sourceErr.Organization)
		})
	}
	assert.Equal(t, domain.AuthorIDFormStable, source.IDForm(aliceAccountID), "IDForm needs no client")
}

func TestBitbucketAuthorSource_FindByNicknameIsNoMatchWithoutARequest(t *testing.T) {
	source, requests := newBitbucketSource(t, statusHandler(http.StatusOK))

	author, found, err := source.FindByNickname(context.Background(), "alice")

	require.NoError(t, err)
	assert.False(t, found)
	assert.Zero(t, author)
	assert.Zero(t, requests.Load(), "Bitbucket has no lookup by nickname")
}
