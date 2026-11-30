package application_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/application"
	"github.com/mptooling/notifycat/internal/feed/domain"
)

const (
	aliceID                = "557058:alice"
	bobID                  = "557058:bob"
	otherTokenID           = "0123456789abcdef0123456789abcdef"
	strangerID             = "557058:stranger"
	unconfiguredRepository = "old/gone"
	apiRepository          = "acme/api"
	webRepository          = "acme/web"
	libRepository          = "acme/lib"
	newRepository          = "acme/new"
)

type authorFeedFixture struct {
	authorSubscriptions *fakeAuthorSubscriptionStore
	pullRequests        *fakePullRequestStore
	deliveries          *fakeDeliveryStore
	catalog             *fakeCatalog
	feed                *application.AuthorFeed
}

func newAuthorFeedFixture() authorFeedFixture {
	fixture := authorFeedFixture{
		authorSubscriptions: &fakeAuthorSubscriptionStore{},
		pullRequests:        &fakePullRequestStore{repositoryErr: errors.New("the author target must use the fetch's repository snapshot")},
		deliveries:          &fakeDeliveryStore{},
		catalog:             &fakeCatalog{repositories: []string{apiRepository, webRepository}},
	}
	fixture.authorSubscriptions.seed(tokenID, aliceID, bobID)
	fixture.feed = application.NewAuthorFeed(domain.AuthorFeedParams{
		AuthorSubscriptions: fixture.authorSubscriptions,
		PullRequests:        fixture.pullRequests,
		Deliveries:          fixture.deliveries,
		Catalog:             fixture.catalog,
	})
	return fixture
}

func authorClaim(stored []string, excluded ...string) domain.TargetClaim {
	return domain.TargetClaim{TokenID: tokenID, DeliveredAt: now, StoredRepositories: stored, ExcludedRepositories: excluded}
}

func TestAuthorFeed_Target(t *testing.T) {
	fixture := newAuthorFeedFixture()

	target := fixture.feed.Target()

	assert.Equal(t, domain.SubscriptionTargetAuthor, target)
}

func TestAuthorFeed_ClaimWithoutAuthorSubscriptionsCallsNothingElse(t *testing.T) {
	fixture := newAuthorFeedFixture()
	fixture.authorSubscriptions.subscriptions = nil
	fixture.authorSubscriptions.seed(otherTokenID, strangerID)

	delivered, err := fixture.feed.Claim(t.Context(), authorClaim([]string{apiRepository, webRepository}))

	require.NoError(t, err)
	assert.Empty(t, delivered)
	assert.Zero(t, fixture.catalog.calls)
	assert.Empty(t, fixture.deliveries.authorClaims)
}

func TestAuthorFeed_ClaimDoesNotReadStoredRepositories(t *testing.T) {
	fixture := newAuthorFeedFixture()

	_, err := fixture.feed.Claim(t.Context(), authorClaim([]string{apiRepository}))

	require.NoError(t, err)
	assert.Zero(t, fixture.pullRequests.repositoryReads)
	require.Len(t, fixture.deliveries.authorClaims, 1)
	assert.Equal(t, []string{apiRepository}, fixture.deliveries.authorClaims[0].Repositories)
}

func TestAuthorFeed_SinceDoesNotReadStoredRepositories(t *testing.T) {
	fixture := newAuthorFeedFixture()

	_, err := fixture.feed.Since(t.Context(), domain.TargetSinceQuery{TokenID: tokenID, Since: now, StoredRepositories: []string{webRepository}})

	require.NoError(t, err)
	assert.Zero(t, fixture.pullRequests.repositoryReads)
	require.Len(t, fixture.pullRequests.authorSinceCalls, 1)
	assert.Equal(t, []string{webRepository}, fixture.pullRequests.authorSinceCalls[0].Repositories)
}

func TestAuthorFeed_ClaimExcludesPartyRepositories(t *testing.T) {
	testCases := []struct {
		name             string
		excluded         []string
		wantRepositories []string
		wantNoClaim      bool
	}{
		{name: "no party repository", wantRepositories: []string{apiRepository, webRepository}},
		{name: "one party repository", excluded: []string{webRepository}, wantRepositories: []string{apiRepository}},
		{name: "every repository in a party", excluded: []string{apiRepository, webRepository}, wantNoClaim: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorFeedFixture()

			_, err := fixture.feed.Claim(t.Context(), authorClaim([]string{apiRepository, webRepository}, testCase.excluded...))

			require.NoError(t, err)
			if testCase.wantNoClaim {
				assert.Empty(t, fixture.deliveries.authorClaims, "an author PR in a party repository comes only through the party claim")
				return
			}
			require.Len(t, fixture.deliveries.authorClaims, 1)
			assert.Equal(t, testCase.wantRepositories, fixture.deliveries.authorClaims[0].Repositories)
		})
	}
}

func TestAuthorFeed_ClaimKeepsTheSnapshot(t *testing.T) {
	fixture := newAuthorFeedFixture()
	fixture.catalog.returnsInput = true
	stored := []string{apiRepository, webRepository}

	_, err := fixture.feed.Claim(t.Context(), authorClaim(stored, apiRepository))

	require.NoError(t, err)
	assert.Equal(t, []string{apiRepository, webRepository}, stored, "the snapshot is shared with the other targets")
}

func TestAuthorFeed_ClaimSkipsUnconfiguredRepositories(t *testing.T) {
	testCases := []struct {
		name             string
		stored           []string
		wantRepositories []string
		wantNoClaim      bool
	}{
		{name: "configured and unconfigured", stored: []string{apiRepository, unconfiguredRepository}, wantRepositories: []string{apiRepository}},
		{name: "only unconfigured", stored: []string{unconfiguredRepository}, wantNoClaim: true},
		{name: "nothing stored", wantNoClaim: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorFeedFixture()

			_, err := fixture.feed.Claim(t.Context(), authorClaim(testCase.stored))

			require.NoError(t, err)
			if testCase.wantNoClaim {
				assert.Empty(t, fixture.deliveries.authorClaims)
				return
			}
			require.Len(t, fixture.deliveries.authorClaims, 1)
			assert.Equal(t, testCase.wantRepositories, fixture.deliveries.authorClaims[0].Repositories)
		})
	}
}

func TestAuthorFeed_ClaimUsesTheTokensAuthors(t *testing.T) {
	fixture := newAuthorFeedFixture()
	fixture.authorSubscriptions.seed(otherTokenID, strangerID)
	fixture.deliveries.authorClaimed = []domain.PullRequest{{Repository: apiRepository, Number: 4}}

	delivered, err := fixture.feed.Claim(t.Context(), authorClaim([]string{apiRepository}))

	require.NoError(t, err)
	require.Len(t, fixture.deliveries.authorClaims, 1)
	claim := fixture.deliveries.authorClaims[0]
	assert.Equal(t, tokenID, claim.TokenID)
	assert.Equal(t, []string{aliceID, bobID}, claim.AuthorIDs)
	assert.Equal(t, now, claim.DeliveredAt)
	assert.Equal(t, []domain.PullRequestKey{{Repository: apiRepository, Number: 4}}, pullRequestKeys(delivered))
}

func TestAuthorFeed_Since(t *testing.T) {
	since := now.Add(-time.Hour)
	fixture := newAuthorFeedFixture()
	fixture.authorSubscriptions.seed(otherTokenID, strangerID)
	fixture.pullRequests.changedByAuthors = []domain.PullRequest{{Repository: apiRepository, Number: 4}}

	changed, err := fixture.feed.Since(t.Context(), domain.TargetSinceQuery{
		TokenID:              tokenID,
		Since:                since,
		StoredRepositories:   []string{apiRepository, webRepository, unconfiguredRepository},
		ExcludedRepositories: []string{webRepository},
	})

	require.NoError(t, err)
	require.Len(t, fixture.pullRequests.authorSinceCalls, 1)
	query := fixture.pullRequests.authorSinceCalls[0]
	assert.Equal(t, tokenID, query.TokenID)
	assert.Equal(t, []string{aliceID, bobID}, query.AuthorIDs)
	assert.Equal(t, []string{apiRepository}, query.Repositories, "party and unconfigured repositories are not searched")
	assert.Equal(t, since, query.Since)
	assert.Equal(t, []domain.PullRequestKey{{Repository: apiRepository, Number: 4}}, pullRequestKeys(changed))
	assert.Empty(t, fixture.deliveries.authorClaims, "a since read never claims")
}

func TestAuthorFeed_SinceWithNothingToSearchMakesNoQuery(t *testing.T) {
	testCases := []struct {
		name      string
		noAuthors bool
		excluded  []string
	}{
		{name: "no author subscriptions", noAuthors: true},
		{name: "every repository in a party", excluded: []string{apiRepository, webRepository}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorFeedFixture()
			if testCase.noAuthors {
				fixture.authorSubscriptions.subscriptions = nil
			}

			changed, err := fixture.feed.Since(t.Context(), domain.TargetSinceQuery{
				TokenID: tokenID, Since: now, StoredRepositories: []string{apiRepository, webRepository}, ExcludedRepositories: testCase.excluded,
			})

			require.NoError(t, err)
			assert.Empty(t, changed)
			assert.Empty(t, fixture.pullRequests.authorSinceCalls)
		})
	}
}

func TestAuthorFeed_StoreErrors(t *testing.T) {
	errList := errors.New("list author subscriptions: database is locked")
	errClaim := errors.New("claim author pull requests: database is locked")
	errChanged := errors.New("changed author pull requests: database is locked")
	testCases := []struct {
		name        string
		since       bool
		breakStores func(fixture authorFeedFixture)
		wantErr     error
	}{
		{name: "claim: list author subscriptions", breakStores: func(fixture authorFeedFixture) { fixture.authorSubscriptions.listErr = errList }, wantErr: errList},
		{name: "claim: claim authors", breakStores: func(fixture authorFeedFixture) { fixture.deliveries.authorClaimErr = errClaim }, wantErr: errClaim},
		{name: "since: list author subscriptions", since: true, breakStores: func(fixture authorFeedFixture) { fixture.authorSubscriptions.listErr = errList }, wantErr: errList},
		{name: "since: changed since by authors", since: true, breakStores: func(fixture authorFeedFixture) { fixture.pullRequests.changedByAuthorsErr = errChanged }, wantErr: errChanged},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorFeedFixture()
			testCase.breakStores(fixture)
			stored := []string{apiRepository}

			var pullRequests []domain.PullRequest
			var err error
			if testCase.since {
				pullRequests, err = fixture.feed.Since(t.Context(), domain.TargetSinceQuery{TokenID: tokenID, Since: now, StoredRepositories: stored})
			} else {
				pullRequests, err = fixture.feed.Claim(t.Context(), authorClaim(stored))
			}

			require.ErrorIs(t, err, testCase.wantErr)
			assert.EqualError(t, err, "author target: "+testCase.wantErr.Error())
			assert.Nil(t, pullRequests)
		})
	}
}
