package application_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/application"
	"github.com/mptooling/notifycat/internal/feed/domain"
)

const (
	authorCacheTTL = time.Hour
	bodyMarker     = "SECRET-BODY"
	aliceEmail     = "alice@example.com"
)

var (
	alice         = domain.Author{ID: "557058:alice", Nickname: "alice", Name: "Alice Jones"}
	aliceNamesake = domain.Author{ID: "557058:namesake", Nickname: "ajones", Name: "alice"}
	bob           = domain.Author{ID: "557058:bob", Nickname: "bob", Name: "Bob Stone"}
	carol         = domain.Author{ID: "557058:carol", Nickname: "carol", Name: "Alina Smith"}
	alexFirst     = domain.Author{ID: "557058:alex-a", Nickname: "alex", Name: "Alex Adams"}
	alexSecond    = domain.Author{ID: "557058:alex-b", Nickname: "alex", Name: "Alex Brown"}
	amy           = domain.Author{ID: "557058:amy", Nickname: "Amy", Name: "Amy Wu"}
)

type authorDirectoryFixture struct {
	source    *fakeAuthorSource
	clock     *fakeClock
	logs      *bytes.Buffer
	directory *application.AuthorDirectory
}

func newAuthorDirectoryFixture(source *fakeAuthorSource, catalog *fakeCatalog) authorDirectoryFixture {
	return newAuthorDirectoryFixtureWithRequestTimeout(source, catalog, 0)
}

func newAuthorDirectoryFixtureWithRequestTimeout(source *fakeAuthorSource, catalog *fakeCatalog, requestTimeout time.Duration) authorDirectoryFixture {
	logger, logs := captureLogger()
	clock := &fakeClock{now: now}
	directory := application.NewAuthorDirectory(domain.AuthorDirectoryParams{
		Source:   source,
		Catalog:  catalog,
		Clock:    clock,
		Settings: domain.AuthorDirectorySettings{CacheTTL: authorCacheTTL, RequestTimeout: requestTimeout},
		Logger:   logger,
	})
	return authorDirectoryFixture{source: source, clock: clock, logs: logs, directory: directory}
}

func twoOrganizationsCatalog() *fakeCatalog {
	return &fakeCatalog{repositories: []string{"acme/api"}, organizations: []string{"beta"}}
}

func twoOrganizationsSource() *fakeAuthorSource {
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{bob, alice, aliceNamesake}}
	source.members["beta"] = domain.OrganizationMembers{Authors: []domain.Author{carol, alice, alexFirst, alexSecond}}
	return source
}

func sourceError(organization string, reason domain.AuthorSourceFailure, status int) error {
	return fmt.Errorf("%s: %w", bodyMarker, &domain.AuthorSourceError{Organization: organization, Reason: reason, Status: status})
}

func TestAuthorDirectory_ListMergesOrganizationsAndSorts(t *testing.T) {
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{bob, alexSecond, amy, alice}}
	source.members["beta"] = domain.OrganizationMembers{Authors: []domain.Author{alexFirst, alice}}
	catalog := &fakeCatalog{repositories: []string{"acme/api", "ACME/web"}, organizations: []string{"Beta"}}
	fixture := newAuthorDirectoryFixture(source, catalog)

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{alexFirst, alexSecond, alice, amy, bob}, authors)
	assert.Equal(t, 1, source.membersCallsFor("acme"))
	assert.Equal(t, 1, source.membersCallsFor("beta"))
}

func TestAuthorDirectory_ListFiltersByQuery(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	authors, err := fixture.directory.List(context.Background(), "ALI")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{aliceNamesake, alice, carol}, authors)
}

func TestAuthorDirectory_ListServesTheCacheWithinTheTTL(t *testing.T) {
	testCases := []struct {
		name      string
		elapsed   time.Duration
		wantCalls int
	}{
		{name: "59 minutes later the entry is fresh", elapsed: 59 * time.Minute, wantCalls: 1},
		{name: "exactly at the TTL the entry is old", elapsed: authorCacheTTL, wantCalls: 2},
		{name: "61 minutes later the entry is old", elapsed: 61 * time.Minute, wantCalls: 2},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())
			_, err := fixture.directory.List(context.Background(), "")
			require.NoError(t, err)
			fixture.clock.advance(testCase.elapsed)

			_, err = fixture.directory.List(context.Background(), "")

			require.NoError(t, err)
			assert.Equal(t, testCase.wantCalls, fixture.source.membersCallsFor("acme"))
			assert.Equal(t, testCase.wantCalls, fixture.source.membersCallsFor("beta"))
		})
	}
}

func TestAuthorDirectory_ConcurrentMissesShareOneCall(t *testing.T) {
	const callers = 16
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	source.releaseMembers = make(chan struct{})
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
	var started, finished sync.WaitGroup
	started.Add(callers)
	finished.Add(callers)
	results := make([][]domain.Author, callers)
	errs := make([]error, callers)
	for caller := range callers {
		go func() {
			defer finished.Done()
			started.Done()
			results[caller], errs[caller] = fixture.directory.List(context.Background(), "")
		}()
	}
	started.Wait()
	require.Eventually(t, func() bool { return source.membersCallsFor("acme") > 0 }, time.Second, time.Millisecond)
	// Gives every caller time to reach the directory, so a missing singleflight makes more calls.
	time.Sleep(50 * time.Millisecond)

	close(source.releaseMembers)
	finished.Wait()

	assert.Equal(t, 1, source.membersCallsFor("acme"))
	for caller := range callers {
		require.NoError(t, errs[caller])
		assert.Equal(t, []domain.Author{alice, bob}, results[caller])
	}
}

func TestAuthorDirectory_CancelledFirstCallerDoesNotFailTheOthers(t *testing.T) {
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	source.releaseMembers = make(chan struct{})
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := fixture.directory.List(firstCtx, "")
		firstDone <- err
	}()
	require.Eventually(t, func() bool { return source.membersCallsFor("acme") > 0 }, time.Second, time.Millisecond)
	type listResult struct {
		authors []domain.Author
		err     error
	}
	secondDone := make(chan listResult, 1)
	go func() {
		authors, err := fixture.directory.List(context.Background(), "")
		secondDone <- listResult{authors: authors, err: err}
	}()

	cancelFirst()

	select {
	case <-firstDone:
	case <-time.After(time.Second):
		require.FailNow(t, "a cancelled caller stops waiting for the shared refresh")
	}
	close(source.releaseMembers)
	second := <-secondDone
	require.NoError(t, second.err)
	assert.Equal(t, []domain.Author{alice, bob}, second.authors)
	assert.Equal(t, 1, source.membersCallsFor("acme"))
	assert.False(t, source.callWithoutDeadline, "the shared refresh has its own timeout")
	assert.NotContains(t, fixture.logs.String(), "level=WARN")
}

func TestAuthorDirectory_FailedRefreshIsNotRetriedWithinTheInterval(t *testing.T) {
	testCases := []struct {
		name        string
		withEntry   bool
		wantAuthors []domain.Author
		wantErr     error
		wantMessage string
	}{
		{name: "without an entry", wantErr: domain.ErrAuthorDirectoryUnavailable, wantMessage: "feed author directory unavailable"},
		{name: "with an old entry", withEntry: true, wantAuthors: []domain.Author{alice, bob}, wantMessage: "feed author directory refresh failed"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := newFakeAuthorSource()
			source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
			fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
			if testCase.withEntry {
				_, err := fixture.directory.List(context.Background(), "")
				require.NoError(t, err)
				fixture.clock.advance(authorCacheTTL)
			}
			source.setMembersErr("acme", sourceError("acme", domain.AuthorSourceFailureRequestFailed, 0))
			_, _ = fixture.directory.List(context.Background(), "")
			fixture.clock.advance(domain.AuthorDirectoryRetryInterval - time.Second)

			authors, err := fixture.directory.List(context.Background(), "")

			assert.ErrorIs(t, err, testCase.wantErr)
			assert.Equal(t, testCase.wantAuthors, authors)
			wantCalls := 1
			if testCase.withEntry {
				wantCalls = 2
			}
			assert.Equal(t, wantCalls, source.membersCallsFor("acme"), "a failed refresh is not retried within the interval")
			assert.Equal(t, 1, strings.Count(fixture.logs.String(), testCase.wantMessage))
		})
	}
}

func TestAuthorDirectory_FailedRefreshIsRetriedAfterTheInterval(t *testing.T) {
	source := newFakeAuthorSource()
	source.membersErr["acme"] = sourceError("acme", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
	_, err := fixture.directory.List(context.Background(), "")
	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	fixture.clock.advance(domain.AuthorDirectoryRetryInterval)
	source.setMembersErr("acme", nil)
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{alice, bob}, authors)
	assert.Equal(t, 2, source.membersCallsFor("acme"))
}

func TestAuthorDirectory_ListServesAnOldEntryWhenARefreshFails(t *testing.T) {
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	fixture.clock.advance(61 * time.Minute)
	source.setMembersErr("acme", sourceError("acme", domain.AuthorSourceFailureForbidden, 403))

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{alice, bob}, authors)
	assert.Equal(t, 2, source.membersCallsFor("acme"), "an old entry is refreshed")
	logs := fixture.logs.String()
	assert.Contains(t, logs, "level=WARN msg=\"feed author directory refresh failed\"")
	assert.Contains(t, logs, "organization=acme")
	assert.Contains(t, logs, "reason=forbidden")
	assert.Contains(t, logs, "status=403")
	assert.NotContains(t, logs, bodyMarker)
	assert.NotContains(t, logs, "feed author directory unavailable")
}

func TestAuthorDirectory_ListWithOneFailedOrganizationReturnsTheOthers(t *testing.T) {
	source := twoOrganizationsSource()
	source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{aliceNamesake, alice, bob}, authors)
	logs := fixture.logs.String()
	assert.Equal(t, 1, strings.Count(logs, "level=WARN"))
	assert.Contains(t, logs, "msg=\"feed author directory unavailable\" organization=beta reason=forbidden status=403")
	assert.NotContains(t, logs, bodyMarker)
}

func TestAuthorDirectory_ListWhenEveryOrganizationFails(t *testing.T) {
	source := newFakeAuthorSource()
	source.membersErr["acme"] = sourceError("acme", domain.AuthorSourceFailureUnauthorized, 401)
	source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	authors, err := fixture.directory.List(context.Background(), "")

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.Empty(t, authors)
	assert.NotContains(t, err.Error(), bodyMarker)
}

func TestAuthorDirectory_WithoutOrganizations(t *testing.T) {
	source := twoOrganizationsSource()
	source.users[alice.ID] = alice
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{})

	authors, listErr := fixture.directory.List(context.Background(), "")
	lookup, resolveErr := fixture.directory.Resolve(context.Background(), alice.ID)

	require.NoError(t, listErr)
	require.NoError(t, resolveErr)
	assert.Empty(t, authors)
	assert.Empty(t, lookup.Matches, "no organization means every author is unknown")
	assert.Empty(t, source.memberCalls)
	assert.Empty(t, source.findByIDCalls)
}

func TestAuthorDirectory_ResolveNickname(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "  alice ")

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: "alice", Matches: []domain.Author{alice}, Verified: true}, lookup,
		"a nickname wins over a display name, and one person in two organizations is one match")
}

func TestAuthorDirectory_ResolveDisplayNameWhenNoNicknameMatches(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "Alina Smith")

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: "Alina Smith", Matches: []domain.Author{carol}, Verified: true}, lookup)
}

func TestAuthorDirectory_ResolveIsCaseInsensitive(t *testing.T) {
	testCases := []struct {
		name  string
		value string
		want  domain.Author
	}{
		{name: "nickname", value: "CAROL", want: carol},
		{name: "display name", value: "bob STONE", want: bob},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), testCase.value)

			require.NoError(t, err)
			assert.Equal(t, []domain.Author{testCase.want}, lookup.Matches)
		})
	}
}

func TestAuthorDirectory_ResolveEmptyValueIsUnknown(t *testing.T) {
	nameless := domain.Author{ID: "557058:nameless", Nickname: "", Name: ""}
	source := twoOrganizationsSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{nameless, bob}}
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "   ")

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches, "an empty value never matches a member with an empty nickname or name")
}

func TestAuthorDirectory_ResolveAmbiguousNickname(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "alex")

	require.NoError(t, err)
	assert.ElementsMatch(t, []domain.Author{alexFirst, alexSecond}, lookup.Matches)
}

func TestAuthorDirectory_ResolveUnknownWhenEveryListIsComplete(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "zed")

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
}

func TestAuthorDirectory_ResolveNotFoundWithAFailedOrganizationIsUnavailable(t *testing.T) {
	testCases := []struct {
		name        string
		value       string
		wantErr     error
		wantMatches []domain.Author
	}{
		{name: "nobody matches", value: "zed", wantErr: domain.ErrAuthorDirectoryUnavailable},
		{name: "a member of the read organization matches", value: "bob", wantMatches: []domain.Author{bob}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureRequestFailed, 0)
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), testCase.value)

			assert.ErrorIs(t, err, testCase.wantErr)
			assert.Equal(t, testCase.wantMatches, lookup.Matches)
		})
	}
}

func TestAuthorDirectory_ResolveNotFoundInATruncatedListIsUnavailable(t *testing.T) {
	testCases := []struct {
		name        string
		value       string
		wantErr     error
		wantMatches []domain.Author
	}{
		{name: "nobody matches", value: "zed", wantErr: domain.ErrAuthorDirectoryUnavailable},
		{name: "a member in the truncated list matches", value: "bob", wantMatches: []domain.Author{bob}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{bob}, Truncated: true}
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), testCase.value)

			assert.ErrorIs(t, err, testCase.wantErr)
			assert.Equal(t, testCase.wantMatches, lookup.Matches)
		})
	}
}

func TestAuthorDirectory_ResolveStableIDInTheListNeedsNoLookup(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)

	lookup, err := fixture.directory.Resolve(context.Background(), carol.ID)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: carol.ID, Matches: []domain.Author{carol}, Verified: true}, lookup)
	assert.Empty(t, fixture.source.findByIDCalls)
}

func TestAuthorDirectory_ResolveStableIDOutsideTheWorkspaceIsVerifiedByLookup(t *testing.T) {
	outsider := domain.Author{ID: "557058:outsider", Nickname: "outsider", Name: "Out Sider"}
	source := twoOrganizationsSource()
	source.users[outsider.ID] = outsider
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), outsider.ID)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: outsider.ID, Matches: []domain.Author{outsider}, Verified: true}, lookup)
	assert.Equal(t, []string{outsider.ID}, source.findByIDCalls)
}

func TestAuthorDirectory_ResolveStableIDOnAColdCacheCallsOnlyFindByID(t *testing.T) {
	source := twoOrganizationsSource()
	source.users[carol.ID] = carol
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), carol.ID)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: carol.ID, Matches: []domain.Author{carol}, Verified: true}, lookup)
	assert.Empty(t, source.memberCalls, "a stable ID never fills the cache")
	assert.Equal(t, []string{carol.ID}, source.findByIDCalls)
}

func TestAuthorDirectory_ResolveStableIDWhenEveryOrganizationFailsIsVerifiedByLookup(t *testing.T) {
	source := newFakeAuthorSource()
	source.membersErr["acme"] = sourceError("acme", domain.AuthorSourceFailureForbidden, 403)
	source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	source.users[carol.ID] = carol
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)

	lookup, err := fixture.directory.Resolve(context.Background(), carol.ID)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: carol.ID, Matches: []domain.Author{carol}, Verified: true}, lookup)
}

func TestAuthorDirectory_ResolveStableIDThatTheHostDoesNotKnowIsUnknown(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "557058:nobody")

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
}

func TestAuthorDirectory_ResolveStableIDWhenTheHostFailsIsUnverified(t *testing.T) {
	const unknownID = "557058:unchecked"
	source := twoOrganizationsSource()
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), unknownID)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: unknownID, Matches: []domain.Author{{ID: unknownID}}, Verified: false}, lookup)
	logs := fixture.logs.String()
	assert.Contains(t, logs, "level=WARN msg=\"feed author directory unavailable\"")
	assert.Contains(t, logs, "reason=request_failed")
	assert.NotContains(t, logs, "feed author not verified", "the use case logs the unverified IDs with the token")
	assert.NotContains(t, logs, bodyMarker)
}

func TestAuthorDirectory_ResolveAliasStoresTheAccountID(t *testing.T) {
	const alias = "{0b5d6a3e-0000-4000-8000-000000000001}"
	canonical := domain.Author{ID: "557058:0b5d6a3e-0000-4000-8000-000000000001", Nickname: "dora", Name: "Dora Lee"}
	source := twoOrganizationsSource()
	source.users[alias] = canonical
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), alias)

	require.NoError(t, err)
	require.Len(t, lookup.Matches, 1)
	assert.Equal(t, canonical.ID, lookup.Matches[0].ID, "a {uuid} is never stored as the author ID")
	assert.True(t, lookup.Verified)
	assert.Equal(t, []string{alias}, source.findByIDCalls)
}

func TestAuthorDirectory_ResolveAliasThatTheHostDoesNotKnowIsUnknown(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), "{0b5d6a3e-0000-4000-8000-000000000002}")

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
}

func TestAuthorDirectory_ResolveAliasWhenTheHostFailsIsUnavailable(t *testing.T) {
	const alias = "{0b5d6a3e-0000-4000-8000-000000000003}"
	source := twoOrganizationsSource()
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureUnauthorized, 401)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), alias)

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.Empty(t, lookup.Matches)
	logs := fixture.logs.String()
	assert.Contains(t, logs, "level=WARN msg=\"feed author directory unavailable\"")
	assert.Contains(t, logs, "reason=unauthorized status=401")
	assert.NotContains(t, logs, alias)
	assert.NotContains(t, logs, bodyMarker)
}

func TestAuthorDirectory_ResolveEmail(t *testing.T) {
	testCases := []struct {
		name        string
		acmeMatches []domain.Author
		betaMatches []domain.Author
		betaErr     error
		wantErr     error
		wantMatches []domain.Author
	}{
		{
			name:        "one person in two organizations is found",
			acmeMatches: []domain.Author{alice},
			betaMatches: []domain.Author{alice},
			wantMatches: []domain.Author{alice},
		},
		{
			name:        "two people are ambiguous",
			acmeMatches: []domain.Author{alice},
			betaMatches: []domain.Author{carol},
			wantMatches: []domain.Author{alice, carol},
		},
		{
			name:        "a failed organization does not hide a match",
			acmeMatches: []domain.Author{alice},
			betaErr:     sourceError("beta", domain.AuthorSourceFailureRequestFailed, 0),
			wantMatches: []domain.Author{alice},
		},
		{
			name:    "a failed organization without a match is unavailable",
			betaErr: sourceError("beta", domain.AuthorSourceFailureRequestFailed, 0),
			wantErr: domain.ErrAuthorDirectoryUnavailable,
		},
		{
			name:    "nobody in any organization is unknown",
			wantErr: nil,
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.emailMatches[emailKey{organization: "acme", email: aliceEmail}] = testCase.acmeMatches
			source.emailMatches[emailKey{organization: "beta", email: aliceEmail}] = testCase.betaMatches
			source.emailMatches[emailKey{organization: "acme", email: "other@example.com"}] = []domain.Author{bob}
			if testCase.betaErr != nil {
				source.emailErr["beta"] = testCase.betaErr
			}
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), aliceEmail)

			assert.ErrorIs(t, err, testCase.wantErr)
			assert.ElementsMatch(t, testCase.wantMatches, lookup.Matches)
			assert.Empty(t, source.memberCalls, "an email is never matched against the member list")
		})
	}
}

func TestAuthorDirectory_ResolveEmailForbiddenIsUnknown(t *testing.T) {
	source := twoOrganizationsSource()
	source.emailErr["acme"] = sourceError("acme", domain.AuthorSourceFailureForbidden, 403)
	source.emailErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookup, err := fixture.directory.Resolve(context.Background(), aliceEmail)

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
	assert.ElementsMatch(t, []emailKey{{organization: "acme", email: aliceEmail}, {organization: "beta", email: aliceEmail}}, source.findByEmailKey)
}

func TestAuthorDirectory_CachedNeverCallsTheSource(t *testing.T) {
	source := twoOrganizationsSource()
	source.users[alice.ID] = alice
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	cached := fixture.directory.Cached([]string{alice.ID, bob.ID})

	assert.Empty(t, cached)
	assert.NotNil(t, cached)
	assert.Empty(t, source.memberCalls)
	assert.Empty(t, source.findByIDCalls)
}

func TestAuthorDirectory_CachedReadsOldEntries(t *testing.T) {
	source := twoOrganizationsSource()
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	fixture.clock.advance(2 * authorCacheTTL)

	cached := fixture.directory.Cached([]string{alice.ID, carol.ID, "557058:unknown"})

	assert.Equal(t, map[string]domain.Author{alice.ID: alice, carol.ID: carol}, cached)
	assert.Equal(t, 1, source.membersCallsFor("acme"))
	assert.Equal(t, 1, source.membersCallsFor("beta"))
}

func TestAuthorDirectory_LogsNoNames(t *testing.T) {
	const alias = "{0b5d6a3e-0000-4000-8000-000000000004}"
	source := twoOrganizationsSource()
	source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	source.emailErr["acme"] = sourceError("acme", domain.AuthorSourceFailureRequestFailed, 0)
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	ctx := context.Background()
	_, _ = fixture.directory.List(ctx, "alice")
	fixture.clock.advance(2 * authorCacheTTL)
	source.setMembersErr("acme", sourceError("acme", domain.AuthorSourceFailureForbidden, 403))
	typedValues := []string{"alice", "Alice Jones", "Bob Stone", "zed", aliceEmail, alias, "557058:unchecked"}

	for _, value := range typedValues {
		_, _ = fixture.directory.Resolve(ctx, value)
	}

	logs := fixture.logs.String()
	require.Contains(t, logs, "feed author directory refresh failed")
	require.Contains(t, logs, "feed author directory unavailable")
	for _, secret := range []string{alice.Nickname, alice.Name, bob.Nickname, bob.Name, "zed", aliceEmail, "example.com", alias, bodyMarker} {
		assert.NotContains(t, logs, secret)
	}
}

func uncheckedIDs(count int) []string {
	ids := make([]string, 0, count)
	for index := range count {
		ids = append(ids, fmt.Sprintf("557058:unchecked-%d", index))
	}
	return ids
}

func TestAuthorDirectory_StopsHostCallsAfterTheFirstFailureInARequest(t *testing.T) {
	source := twoOrganizationsSource()
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	stableIDs := uncheckedIDs(10)

	lookups, err := fixture.directory.ResolveAll(context.Background(), stableIDs)

	require.NoError(t, err)
	assert.Len(t, source.findByIDCalls, 1, "the first failure stops the host calls of the request")
	require.Len(t, lookups, len(stableIDs))
	for index, stableID := range stableIDs {
		assert.Equal(t, domain.AuthorLookup{Value: stableID, Matches: []domain.Author{{ID: stableID}}}, lookups[index])
	}
}

func TestAuthorDirectory_HostCallsStopOnlyForTheFailedRequest(t *testing.T) {
	source := twoOrganizationsSource()
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	_, err := fixture.directory.ResolveAll(context.Background(), uncheckedIDs(2))
	require.NoError(t, err)

	_, err = fixture.directory.ResolveAll(context.Background(), uncheckedIDs(2))

	require.NoError(t, err)
	assert.Len(t, source.findByIDCalls, 2, "each request asks the host again")
}

func TestAuthorDirectory_AfterAHostFailureValuesThatNeedTheHostAreUnavailable(t *testing.T) {
	testCases := []struct {
		name          string
		value         string
		warmCache     bool
		wantErr       error
		wantMatches   []domain.Author
		wantMemberUse int
	}{
		{name: "an alias", value: "{0b5d6a3e-0000-4000-8000-000000000005}", wantErr: domain.ErrAuthorDirectoryUnavailable},
		{name: "an email", value: aliceEmail, wantErr: domain.ErrAuthorDirectoryUnavailable},
		{name: "a name on a cold cache", value: "bob", wantErr: domain.ErrAuthorDirectoryUnavailable},
		{name: "a name in a warm cache", value: "bob", warmCache: true, wantMatches: []domain.Author{bob}, wantMemberUse: 1},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
			source.emailMatches[emailKey{organization: "acme", email: aliceEmail}] = []domain.Author{alice}
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
			if testCase.warmCache {
				_, err := fixture.directory.List(context.Background(), "")
				require.NoError(t, err)
			}

			lookups, err := fixture.directory.ResolveAll(context.Background(), []string{"557058:unchecked", testCase.value})

			require.ErrorIs(t, err, testCase.wantErr)
			assert.Len(t, source.findByIDCalls, 1)
			assert.Empty(t, source.findByEmailKey)
			assert.Equal(t, testCase.wantMemberUse, source.membersCallsFor("acme"), "only a warm cache was read from the host, before the request")
			if testCase.wantErr == nil {
				require.Len(t, lookups, 2)
				assert.Equal(t, testCase.wantMatches, lookups[1].Matches)
			}
		})
	}
}

func TestAuthorDirectory_AForbiddenEmailFilterDoesNotStopHostCalls(t *testing.T) {
	source := twoOrganizationsSource()
	source.emailErr["acme"] = sourceError("acme", domain.AuthorSourceFailureForbidden, 403)
	source.emailErr["beta"] = sourceError("beta", domain.AuthorSourceFailureForbidden, 403)
	source.users[carol.ID] = carol
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	lookups, err := fixture.directory.ResolveAll(context.Background(), []string{aliceEmail, "bob@example.com", carol.ID})

	require.NoError(t, err)
	require.Len(t, lookups, 3)
	assert.Empty(t, lookups[0].Matches)
	assert.Empty(t, lookups[1].Matches)
	assert.Equal(t, []domain.Author{carol}, lookups[2].Matches)
	assert.Len(t, source.findByEmailKey, 4, "a forbidden filter is an answer, so every organization is asked")
	assert.Equal(t, []string{carol.ID}, source.findByIDCalls)
}

func directoryWithARefreshThatWaits(t *testing.T) authorDirectoryFixture {
	t.Helper()
	return directoryWithARefreshThatWaitsAndRequestTimeout(t, 0)
}

func directoryWithARefreshThatWaitsAndRequestTimeout(t *testing.T, requestTimeout time.Duration) authorDirectoryFixture {
	t.Helper()
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	fixture := newAuthorDirectoryFixtureWithRequestTimeout(source, &fakeCatalog{repositories: []string{"acme/api"}}, requestTimeout)
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	fixture.clock.advance(authorCacheTTL)
	source.releaseMembers = make(chan struct{})
	t.Cleanup(func() { close(source.releaseMembers) })
	return fixture
}

func coldDirectoryWithARefreshThatWaits(t *testing.T, requestTimeout time.Duration) authorDirectoryFixture {
	t.Helper()
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	source.gateMembers(t, "acme")
	return newAuthorDirectoryFixtureWithRequestTimeout(source, &fakeCatalog{repositories: []string{"acme/api"}}, requestTimeout)
}

func TestAuthorDirectory_ListAfterTheDeadlineWithNoListInMemoryIsUnavailable(t *testing.T) {
	fixture := coldDirectoryWithARefreshThatWaits(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	authors, err := fixture.directory.List(ctx, "")

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.Empty(t, authors)
}

func TestAuthorDirectory_ResolveAfterTheDeadlineIsUnavailable(t *testing.T) {
	fixture := directoryWithARefreshThatWaits(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	lookups, err := fixture.directory.ResolveAll(ctx, []string{"zed"})

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable, "a name the old list does not hold is not unknown when the request ran out of time")
	assert.Empty(t, lookups)
}

func TestAuthorDirectory_ResolveNameAsksTheHostWhenTheCacheHasNoMatch(t *testing.T) {
	privateMember := domain.Author{ID: "557058:private", Nickname: "pat", Name: "Pat Private"}
	testCases := []struct {
		name          string
		value         string
		hostErr       error
		failedMembers bool
		wantErr       error
		wantLookup    domain.AuthorLookup
		wantHostCalls []string
	}{
		{
			name:          "a cached match needs no host lookup",
			value:         "bob",
			wantLookup:    domain.AuthorLookup{Value: "bob", Matches: []domain.Author{bob}, Verified: true},
			wantHostCalls: nil,
		},
		{
			name:          "found by the host lookup",
			value:         "pat",
			wantLookup:    domain.AuthorLookup{Value: "pat", Matches: []domain.Author{privateMember}, Verified: true},
			wantHostCalls: []string{"pat"},
		},
		{
			name:          "found by the host lookup while an organization failed",
			value:         "pat",
			failedMembers: true,
			wantLookup:    domain.AuthorLookup{Value: "pat", Matches: []domain.Author{privateMember}, Verified: true},
			wantHostCalls: []string{"pat"},
		},
		{
			name:          "not found and every list complete is unknown",
			value:         "zed",
			wantLookup:    domain.AuthorLookup{Value: "zed"},
			wantHostCalls: []string{"zed"},
		},
		{
			name:          "a host error is unavailable",
			value:         "zed",
			hostErr:       sourceError("", domain.AuthorSourceFailureRequestFailed, 0),
			wantErr:       domain.ErrAuthorDirectoryUnavailable,
			wantLookup:    domain.AuthorLookup{Value: "zed"},
			wantHostCalls: []string{"zed"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.nicknames = map[string]domain.Author{privateMember.Nickname: privateMember}
			source.findByNicknameErr = testCase.hostErr
			if testCase.failedMembers {
				source.membersErr["beta"] = sourceError("beta", domain.AuthorSourceFailureRequestFailed, 0)
			}
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), testCase.value)

			require.ErrorIs(t, err, testCase.wantErr)
			assert.Equal(t, testCase.wantLookup, lookup)
			assert.Equal(t, testCase.wantHostCalls, source.findByNicknameCalls)
		})
	}
}

func TestAuthorDirectory_AfterAHostFailureANameNotInTheCacheIsNotLookedUp(t *testing.T) {
	source := twoOrganizationsSource()
	source.findByIDErr = sourceError("", domain.AuthorSourceFailureRequestFailed, 0)
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)

	_, err = fixture.directory.ResolveAll(context.Background(), []string{"557058:unchecked", "zed"})

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.Empty(t, source.findByNicknameCalls)
}

func TestAuthorDirectory_ResolveNotFoundInAnOldListAfterAFailedRefreshIsUnavailable(t *testing.T) {
	testCases := []struct {
		name            string
		value           string
		secondRequest   bool
		wantErr         error
		wantMatches     []domain.Author
		wantMemberCalls int
	}{
		{name: "nobody matches", value: "zed", wantErr: domain.ErrAuthorDirectoryUnavailable, wantMemberCalls: 2},
		{name: "nobody matches within the retry interval", value: "zed", secondRequest: true, wantErr: domain.ErrAuthorDirectoryUnavailable, wantMemberCalls: 2},
		{name: "a member of the old list matches", value: "bob", wantMatches: []domain.Author{bob}, wantMemberCalls: 2},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := newFakeAuthorSource()
			source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
			fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
			_, err := fixture.directory.List(context.Background(), "")
			require.NoError(t, err)
			fixture.clock.advance(61 * time.Minute)
			source.setMembersErr("acme", sourceError("acme", domain.AuthorSourceFailureRequestFailed, 500))
			if testCase.secondRequest {
				_, _ = fixture.directory.List(context.Background(), "")
			}

			lookup, err := fixture.directory.Resolve(context.Background(), testCase.value)

			require.ErrorIs(t, err, testCase.wantErr)
			assert.Equal(t, testCase.wantMatches, lookup.Matches)
			assert.Equal(t, testCase.wantMemberCalls, source.membersCallsFor("acme"))
		})
	}
}

func TestAuthorDirectory_ResolveNotFoundAfterARefreshSucceededAgainIsUnknown(t *testing.T) {
	source := newFakeAuthorSource()
	source.members["acme"] = domain.OrganizationMembers{Authors: []domain.Author{alice, bob}}
	fixture := newAuthorDirectoryFixture(source, &fakeCatalog{repositories: []string{"acme/api"}})
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	fixture.clock.advance(61 * time.Minute)
	source.setMembersErr("acme", sourceError("acme", domain.AuthorSourceFailureRequestFailed, 500))
	_, _ = fixture.directory.List(context.Background(), "")
	fixture.clock.advance(domain.AuthorDirectoryRetryInterval)
	source.setMembersErr("acme", nil)

	lookup, err := fixture.directory.Resolve(context.Background(), "zed")

	require.NoError(t, err)
	assert.Empty(t, lookup.Matches)
	assert.Equal(t, 3, source.membersCallsFor("acme"))
}

func TestAuthorDirectory_ResolveStableIDInOtherCaseStoresTheCachedID(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	typed := strings.ToUpper(carol.ID)

	lookup, err := fixture.directory.Resolve(context.Background(), typed)

	require.NoError(t, err)
	assert.Equal(t, domain.AuthorLookup{Value: typed, Matches: []domain.Author{carol}, Verified: true}, lookup)
	assert.Empty(t, fixture.source.findByIDCalls)
}

func TestAuthorDirectory_ResolveStableIDInOtherCaseOutsideTheCache(t *testing.T) {
	const typed = "557058:OUTSIDER"
	outsider := domain.Author{ID: "557058:outsider", Nickname: "outsider"}
	testCases := []struct {
		name        string
		hostErr     error
		wantLookup  domain.AuthorLookup
		wantComment string
	}{
		{
			name:        "a verified lookup stores the host's ID",
			wantLookup:  domain.AuthorLookup{Value: typed, Matches: []domain.Author{outsider}, Verified: true},
			wantComment: "the host's ID is the stored one",
		},
		{
			name:        "an unverified ID keeps the typed value",
			hostErr:     sourceError("", domain.AuthorSourceFailureRequestFailed, 0),
			wantLookup:  domain.AuthorLookup{Value: typed, Matches: []domain.Author{{ID: typed}}},
			wantComment: "no case rule is assumed for an ID the host did not check",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := twoOrganizationsSource()
			source.users[typed] = outsider
			source.findByIDErr = testCase.hostErr
			fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

			lookup, err := fixture.directory.Resolve(context.Background(), typed)

			require.NoError(t, err)
			assert.Equal(t, testCase.wantLookup, lookup, testCase.wantComment)
		})
	}
}

func TestAuthorDirectory_CachedMatchesTheExactID(t *testing.T) {
	fixture := newAuthorDirectoryFixture(twoOrganizationsSource(), twoOrganizationsCatalog())
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)

	cached := fixture.directory.Cached([]string{strings.ToUpper(carol.ID), alice.ID})

	assert.Equal(t, map[string]domain.Author{alice.ID: alice}, cached, "a stored ID in another case is not the member's ID")
}

func TestAuthorDirectory_ADeadlineIsNotLoggedAsAHostFailure(t *testing.T) {
	source := twoOrganizationsSource()
	source.findByIDWaits = true
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := fixture.directory.ResolveAll(ctx, []string{"{0b5d6a3e-0000-4000-8000-000000000006}"})

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.NotContains(t, fixture.logs.String(), "feed author directory unavailable")
}

func TestAuthorDirectory_AnEmailFailureStopsTheLaterOrganizationsOfTheRequest(t *testing.T) {
	source := twoOrganizationsSource()
	source.emailErr["acme"] = sourceError("acme", domain.AuthorSourceFailureRequestFailed, 500)
	source.emailMatches[emailKey{organization: "beta", email: aliceEmail}] = []domain.Author{alice}
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())

	_, err := fixture.directory.Resolve(context.Background(), aliceEmail)

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	assert.Equal(t, []emailKey{{organization: "acme", email: aliceEmail}}, source.findByEmailKey, "the first host failure stops the host calls of the request")
}

func TestAuthorDirectory_ListEndsAtTheRequestTimeout(t *testing.T) {
	fixture := coldDirectoryWithARefreshThatWaits(t, 20*time.Millisecond)
	type listResult struct {
		authors []domain.Author
		err     error
	}
	done := make(chan listResult, 1)

	go func() {
		authors, err := fixture.directory.List(context.Background(), "")
		done <- listResult{authors: authors, err: err}
	}()

	select {
	case result := <-done:
		require.ErrorIs(t, result.err, domain.ErrAuthorDirectoryUnavailable)
		assert.Empty(t, result.authors)
	case <-time.After(time.Second):
		require.FailNow(t, "List waits past its request timeout")
	}
}

func TestAuthorDirectory_ResolveAllEndsAtTheRequestTimeout(t *testing.T) {
	fixture := directoryWithARefreshThatWaitsAndRequestTimeout(t, 20*time.Millisecond)
	done := make(chan error, 1)

	go func() {
		_, err := fixture.directory.ResolveAll(context.Background(), []string{"zed"})
		done <- err
	}()

	select {
	case err := <-done:
		require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	case <-time.After(time.Second):
		require.FailNow(t, "ResolveAll waits past its request timeout")
	}
}

func TestAuthorDirectory_ResolveAllRunsUnderTheRequestTimeout(t *testing.T) {
	testCases := []struct {
		name           string
		requestTimeout time.Duration
		wantTimeout    time.Duration
	}{
		{name: "a set timeout is used", requestTimeout: time.Minute, wantTimeout: time.Minute},
		{name: "zero falls back to the default", requestTimeout: 0, wantTimeout: domain.AuthorRequestTimeout},
		{name: "a negative timeout falls back to the default", requestTimeout: -time.Second, wantTimeout: domain.AuthorRequestTimeout},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := newFakeAuthorSource()
			source.users[alice.ID] = alice
			fixture := newAuthorDirectoryFixtureWithRequestTimeout(source, &fakeCatalog{repositories: []string{"acme/api"}}, testCase.requestTimeout)
			started := time.Now()

			lookups, err := fixture.directory.ResolveAll(context.Background(), []string{alice.ID})

			require.NoError(t, err)
			require.Len(t, lookups, 1)
			assert.Equal(t, []domain.Author{alice}, lookups[0].Matches)
			require.Len(t, source.findByIDDeadlines, 1)
			assert.WithinDuration(t, started.Add(testCase.wantTimeout), source.findByIDDeadlines[0], time.Second)
		})
	}
}

func TestAuthorDirectory_ListWithAZeroRequestTimeoutUsesTheDefault(t *testing.T) {
	fixture := newAuthorDirectoryFixtureWithRequestTimeout(twoOrganizationsSource(), twoOrganizationsCatalog(), 0)

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err, "a zero timeout is never an expired deadline")
	assert.Len(t, authors, 6)
}

func TestAuthorDirectory_ListReturnsTheFastOrganizationsWhenOneIsSlow(t *testing.T) {
	source := twoOrganizationsSource()
	releaseAcme := source.gateMembers(t, "acme")
	fixture := newAuthorDirectoryFixtureWithRequestTimeout(source, twoOrganizationsCatalog(), 50*time.Millisecond)

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err, "one slow organization does not hide the others")
	assert.Equal(t, []domain.Author{alexFirst, alexSecond, alice, carol}, authors)
	assert.NotContains(t, fixture.logs.String(), "level=WARN", "a deadline is not a host failure")
	releaseAcme()
	require.Eventually(t, func() bool {
		refreshed, listErr := fixture.directory.List(context.Background(), "")
		return listErr == nil && len(refreshed) == 6
	}, time.Second, 5*time.Millisecond, "the shared refresh of the slow organization goes on after the deadline")
	assert.Equal(t, 1, source.membersCallsFor("acme"))
}

func TestAuthorDirectory_ListReadsOrganizationsInParallel(t *testing.T) {
	source := twoOrganizationsSource()
	releaseAcme := source.gateMembers(t, "acme")
	releaseBeta := source.gateMembers(t, "beta")
	fixture := newAuthorDirectoryFixture(source, twoOrganizationsCatalog())
	done := make(chan error, 1)
	go func() {
		_, err := fixture.directory.List(context.Background(), "")
		done <- err
	}()

	require.Eventually(t, func() bool {
		return source.membersCallsFor("acme") == 1 && source.membersCallsFor("beta") == 1
	}, time.Second, time.Millisecond, "both organizations start before either returns")

	releaseAcme()
	releaseBeta()
	require.NoError(t, <-done)
}

func TestAuthorDirectory_ListReadsAtMostTheParallelLimitAtATime(t *testing.T) {
	source := newFakeAuthorSource()
	catalog := &fakeCatalog{}
	var releases []func()
	for index := range domain.AuthorDirectoryParallelReads + 1 {
		organization := fmt.Sprintf("org-%d", index)
		catalog.organizations = append(catalog.organizations, organization)
		source.members[organization] = domain.OrganizationMembers{Authors: []domain.Author{{ID: "557058:" + organization}}}
		releases = append(releases, source.gateMembers(t, organization))
	}
	fixture := newAuthorDirectoryFixture(source, catalog)
	done := make(chan error, 1)
	go func() {
		_, err := fixture.directory.List(context.Background(), "")
		done <- err
	}()

	require.Eventually(t, func() bool { return source.startedMembersCalls() == domain.AuthorDirectoryParallelReads }, time.Second, time.Millisecond)
	assert.Never(t, func() bool { return source.startedMembersCalls() > domain.AuthorDirectoryParallelReads }, 50*time.Millisecond, time.Millisecond)

	for _, release := range releases {
		release()
	}
	require.NoError(t, <-done)
	assert.Equal(t, domain.AuthorDirectoryParallelReads+1, source.startedMembersCalls())
}

func TestAuthorDirectory_ListReadsACachedOrganizationWhileOthersAreSlow(t *testing.T) {
	source := newFakeAuthorSource()
	catalog := &fakeCatalog{organizations: []string{"zeta"}}
	source.members["zeta"] = domain.OrganizationMembers{Authors: []domain.Author{carol}}
	fixture := newAuthorDirectoryFixtureWithRequestTimeout(source, catalog, 50*time.Millisecond)
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	for index := range domain.AuthorDirectoryParallelReads {
		organization := fmt.Sprintf("org-%d", index)
		catalog.organizations = append(catalog.organizations, organization)
		source.gateMembers(t, organization)
	}

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []domain.Author{carol}, authors, "a cached organization needs no read slot")
}

func TestAuthorDirectory_ListServesTheOldListOfASlowOrganizationAtTheDeadline(t *testing.T) {
	fixture := directoryWithARefreshThatWaitsAndRequestTimeout(t, 20*time.Millisecond)

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err, "an organization with a list in memory is stale, not failed")
	assert.Equal(t, []domain.Author{alice, bob}, authors)
	assert.Equal(t, 2, fixture.source.membersCallsFor("acme"), "the old entry is past the TTL, so the call starts a refresh")
}

func TestAuthorDirectory_HangingRefreshesDoNotBlockOtherOrganizations(t *testing.T) {
	const hangingOrganizations = domain.AuthorDirectoryParallelReads + 1
	source := newFakeAuthorSource()
	catalog := &fakeCatalog{}
	for index := range hangingOrganizations {
		organization := fmt.Sprintf("org-%d", index)
		catalog.organizations = append(catalog.organizations, organization)
		source.gateMembers(t, organization)
	}
	fixture := newAuthorDirectoryFixtureWithRequestTimeout(source, catalog, 50*time.Millisecond)
	_, err := fixture.directory.List(context.Background(), "")
	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	_, err = fixture.directory.List(context.Background(), "")
	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	require.Equal(t, hangingOrganizations, source.startedMembersCalls(), "every hanging refresh is in flight")
	catalog.organizations = append(catalog.organizations, "zeta")
	source.members["zeta"] = domain.OrganizationMembers{Authors: []domain.Author{carol}}

	authors, err := fixture.directory.List(context.Background(), "")

	require.NoError(t, err, "waiting for a refresh in flight holds no read slot")
	assert.Equal(t, []domain.Author{carol}, authors)
	for index := range hangingOrganizations {
		assert.Equal(t, 1, source.membersCallsFor(fmt.Sprintf("org-%d", index)), "a call joins the refresh in flight")
	}
}

func TestAuthorDirectory_ListReadsAtMostTheParallelLimitAfterEarlierRefreshesEnded(t *testing.T) {
	source := newFakeAuthorSource()
	catalog := &fakeCatalog{}
	for index := range domain.AuthorDirectoryParallelReads + 1 {
		organization := fmt.Sprintf("org-%d", index)
		catalog.organizations = append(catalog.organizations, organization)
		source.members[organization] = domain.OrganizationMembers{Authors: []domain.Author{{ID: "557058:" + organization}}}
	}
	fixture := newAuthorDirectoryFixture(source, catalog)
	_, err := fixture.directory.List(context.Background(), "")
	require.NoError(t, err)
	fixture.clock.advance(authorCacheTTL)
	var releases []func()
	for _, organization := range catalog.organizations {
		releases = append(releases, source.gateMembers(t, organization))
	}
	done := make(chan error, 1)
	go func() {
		_, err := fixture.directory.List(context.Background(), "")
		done <- err
	}()

	require.Eventually(t, func() bool {
		return source.startedMembersCalls() == 2*domain.AuthorDirectoryParallelReads+1
	}, time.Second, time.Millisecond)
	assert.Never(t, func() bool {
		return source.startedMembersCalls() > 2*domain.AuthorDirectoryParallelReads+1
	}, 50*time.Millisecond, time.Millisecond, "a refresh that ended is no longer in flight, so its next refresh needs a slot")

	for _, release := range releases {
		release()
	}
	require.NoError(t, <-done)
}
