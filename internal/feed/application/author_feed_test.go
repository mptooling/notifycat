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
		pullRequests:        &fakePullRequestStore{repositories: []string{apiRepository, webRepository}},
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

func TestAuthorFeed_Target(t *testing.T) {
	fixture := newAuthorFeedFixture()

	target := fixture.feed.Target()

	assert.Equal(t, domain.SubscriptionTargetAuthor, target)
}

func TestAuthorFeed_ClaimWithoutAuthorSubscriptionsCallsNothingElse(t *testing.T) {
	fixture := newAuthorFeedFixture()
	fixture.authorSubscriptions.subscriptions = nil
	fixture.authorSubscriptions.seed(otherTokenID, strangerID)
	fixture.pullRequests.repositoryErr = errors.New("stored repositories must not be read")

	delivered, err := fixture.feed.Claim(t.Context(), domain.TargetClaim{TokenID: tokenID, DeliveredAt: now})

	require.NoError(t, err)
	assert.Empty(t, delivered)
	assert.Zero(t, fixture.catalog.calls)
	assert.Empty(t, fixture.deliveries.authorClaims)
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

			_, err := fixture.feed.Claim(t.Context(), domain.TargetClaim{
				TokenID: tokenID, DeliveredAt: now, ExcludedRepositories: testCase.excluded,
			})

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
			fixture.pullRequests.repositories = testCase.stored

			_, err := fixture.feed.Claim(t.Context(), domain.TargetClaim{TokenID: tokenID, DeliveredAt: now})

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

	delivered, err := fixture.feed.Claim(t.Context(), domain.TargetClaim{TokenID: tokenID, DeliveredAt: now})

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
	fixture.pullRequests.repositories = []string{apiRepository, webRepository, unconfiguredRepository}
	fixture.pullRequests.changedByAuthors = []domain.PullRequest{{Repository: apiRepository, Number: 4}}

	changed, err := fixture.feed.Since(t.Context(), domain.TargetSinceQuery{
		TokenID: tokenID, Since: since, ExcludedRepositories: []string{webRepository},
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
				fixture.pullRequests.repositoryErr = errors.New("stored repositories must not be read")
			}

			changed, err := fixture.feed.Since(t.Context(), domain.TargetSinceQuery{
				TokenID: tokenID, Since: now, ExcludedRepositories: testCase.excluded,
			})

			require.NoError(t, err)
			assert.Empty(t, changed)
			assert.Empty(t, fixture.pullRequests.authorSinceCalls)
		})
	}
}

func TestAuthorFeed_StoreErrors(t *testing.T) {
	errStore := errors.New("database is locked")
	testCases := []struct {
		name        string
		since       bool
		breakStores func(fixture authorFeedFixture)
		wantMessage string
	}{
		{name: "claim: list author subscriptions", breakStores: func(fixture authorFeedFixture) { fixture.authorSubscriptions.listErr = errStore }, wantMessage: "list author subscriptions: database is locked"},
		{name: "claim: stored repositories", breakStores: func(fixture authorFeedFixture) { fixture.pullRequests.repositoryErr = errStore }, wantMessage: "list stored repositories: database is locked"},
		{name: "claim: claim authors", breakStores: func(fixture authorFeedFixture) { fixture.deliveries.authorClaimErr = errStore }, wantMessage: "claim pull requests of authors: database is locked"},
		{name: "since: list author subscriptions", since: true, breakStores: func(fixture authorFeedFixture) { fixture.authorSubscriptions.listErr = errStore }, wantMessage: "list author subscriptions: database is locked"},
		{name: "since: stored repositories", since: true, breakStores: func(fixture authorFeedFixture) { fixture.pullRequests.repositoryErr = errStore }, wantMessage: "list stored repositories: database is locked"},
		{name: "since: changed since by authors", since: true, breakStores: func(fixture authorFeedFixture) { fixture.pullRequests.changedByAuthorsErr = errStore }, wantMessage: "pull requests of authors changed since: database is locked"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAuthorFeedFixture()
			testCase.breakStores(fixture)

			var pullRequests []domain.PullRequest
			var err error
			if testCase.since {
				pullRequests, err = fixture.feed.Since(t.Context(), domain.TargetSinceQuery{TokenID: tokenID, Since: now})
			} else {
				pullRequests, err = fixture.feed.Claim(t.Context(), domain.TargetClaim{TokenID: tokenID, DeliveredAt: now})
			}

			require.ErrorIs(t, err, errStore)
			assert.EqualError(t, err, testCase.wantMessage)
			assert.Nil(t, pullRequests)
		})
	}
}
