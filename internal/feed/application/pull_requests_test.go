package application_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/application"
	"github.com/mptooling/notifycat/internal/feed/domain"
)

type pullRequestsFixture struct {
	subscriptions *fakeSubscriptionStore
	pullRequests  *fakePullRequestStore
	deliveries    *fakeDeliveryStore
	fetches       *fakeFetchStore
	catalog       *fakeCatalog
	clock         *fakeClock
	calls         *callLog
	logs          *bytes.Buffer
	params        domain.PullRequestsParams
	useCase       *application.PullRequests
}

func newPullRequestsFixture(subscribed ...string) pullRequestsFixture {
	calls := &callLog{}
	fixture := pullRequestsFixture{
		subscriptions: &fakeSubscriptionStore{},
		pullRequests:  &fakePullRequestStore{},
		deliveries:    &fakeDeliveryStore{calls: calls},
		fetches:       &fakeFetchStore{calls: calls},
		catalog:       &fakeCatalog{repositories: []string{"acme/api", "acme/new", "acme/web", "acme/lib"}},
		clock:         &fakeClock{now: now},
		calls:         calls,
	}
	fixture.subscriptions.seed(subscribed...)
	logger, logs := captureDebugLogger()
	fixture.logs = logs
	fixture.params = domain.PullRequestsParams{
		Subscriptions: fixture.subscriptions,
		PullRequests:  fixture.pullRequests,
		Deliveries:    fixture.deliveries,
		Fetches:       fixture.fetches,
		Catalog:       fixture.catalog,
		Clock:         fixture.clock,
		Logger:        logger,
	}
	fixture.useCase = application.NewPullRequests(fixture.params)
	return fixture
}

func (fixture *pullRequestsFixture) addTarget(target domain.SubscriptionTarget) *fakeTargetFeed {
	targetFeed := &fakeTargetFeed{target: target, calls: fixture.calls}
	fixture.params.Targets = append(fixture.params.Targets, targetFeed)
	fixture.useCase = application.NewPullRequests(fixture.params)
	return targetFeed
}

func pullRequestKeys(pullRequests []domain.PullRequest) []domain.PullRequestKey {
	keys := make([]domain.PullRequestKey, 0, len(pullRequests))
	for _, pullRequest := range pullRequests {
		keys = append(keys, domain.PullRequestKey{Repository: pullRequest.Repository, Number: pullRequest.Number})
	}
	return keys
}

func TestPullRequests_Next(t *testing.T) {
	testCases := []struct {
		name        string
		subscribed  []string
		stored      []string
		wantClaimed []string
		wantNoClaim bool
	}{
		{name: "unconfigured repository dropped", subscribed: []string{"acme/api", "old/gone"}, wantClaimed: []string{"acme/api"}},
		{name: "all repositories includes later ones", subscribed: []string{"*"}, stored: []string{"acme/api", "acme/new"}, wantClaimed: []string{"acme/api", "acme/new"}},
		{name: "no subscriptions", wantNoClaim: true},
		{name: "all unconfigured", subscribed: []string{"old/gone"}, wantNoClaim: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture(testCase.subscribed...)
			fixture.pullRequests.repositories = testCase.stored
			fixture.deliveries.claimed = []domain.PullRequest{{Repository: "acme/api", Number: 1}}

			delivered, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			assert.Empty(t, fixture.deliveries.partyClaims)
			assert.Equal(t, []fetchRecord{{tokenID: tokenID, fetchedAt: now}}, fixture.fetches.records, "every fetch counts, also one with nothing to claim")
			if testCase.wantNoClaim {
				assert.Empty(t, fixture.deliveries.claims)
				assert.Empty(t, delivered)
				return
			}
			require.Len(t, fixture.deliveries.claims, 1)
			assert.ElementsMatch(t, testCase.wantClaimed, fixture.deliveries.claims[0].Repositories)
			assert.Equal(t, tokenID, fixture.deliveries.claims[0].TokenID)
			assert.Equal(t, now, fixture.deliveries.claims[0].DeliveredAt)
			assert.Len(t, delivered, 1)
		})
	}
}

func TestPullRequests_NextOnASaturday(t *testing.T) {
	saturday := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	fixture := newPullRequestsFixture("acme/api")
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
	fixture.clock.now = saturday
	fixture.deliveries.claimed = []domain.PullRequest{{Repository: "acme/api", Number: 1}}
	fixture.deliveries.partyResult = domain.PartyClaimResult{Delivered: []domain.PullRequest{{Repository: "acme/web", Number: 2}}}

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []domain.PullRequestKey{{Repository: "acme/api", Number: 1}, {Repository: "acme/web", Number: 2}}, pullRequestKeys(delivered))
	require.Len(t, fixture.deliveries.partyClaims, 1)
	assert.Equal(t, "2026-11-07", fixture.deliveries.partyClaims[0].Day)
}

func TestPullRequests_NextCountsLoadsPerUTCDay(t *testing.T) {
	plusTwo := time.FixedZone("plus2", 2*60*60)
	testCases := []struct {
		name    string
		now     time.Time
		wantDay string
	}{
		{name: "23:59 UTC is still the day before", now: time.Date(2026, 11, 4, 1, 59, 0, 0, plusTwo), wantDay: "2026-11-03"},
		{name: "00:00 UTC starts the next day", now: time.Date(2026, 11, 4, 2, 0, 0, 0, plusTwo), wantDay: "2026-11-04"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture()
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
			fixture.clock.now = testCase.now

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			require.Len(t, fixture.deliveries.partyClaims, 1)
			assert.Equal(t, testCase.wantDay, fixture.deliveries.partyClaims[0].Day)
		})
	}
}

func TestPullRequests_NextSplitsSoloAndParty(t *testing.T) {
	fixture := newPullRequestsFixture("acme/api")
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web", "*")
	fixture.pullRequests.repositories = []string{"acme/api", "acme/web", "acme/lib"}

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	require.Len(t, fixture.deliveries.claims, 1)
	assert.Equal(t, []string{"acme/api"}, fixture.deliveries.claims[0].Repositories)
	require.Len(t, fixture.deliveries.partyClaims, 1)
	partyClaim := fixture.deliveries.partyClaims[0]
	assert.ElementsMatch(t, []string{"acme/web", "acme/lib"}, partyClaim.Repositories)
	assert.Equal(t, tokenID, partyClaim.TokenID)
	assert.Equal(t, now, partyClaim.DeliveredAt)
	assert.Equal(t, "2026-11-03", partyClaim.Day)
	assert.Equal(t, now.Add(-24*time.Hour), partyClaim.ActiveSince)
}

func TestPullRequests_NextDropsUnconfiguredPartyRepositories(t *testing.T) {
	fixture := newPullRequestsFixture()
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "*")
	fixture.pullRequests.repositories = []string{"acme/web", "old/gone"}

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	require.Len(t, fixture.deliveries.partyClaims, 1)
	assert.Equal(t, []string{"acme/web"}, fixture.deliveries.partyClaims[0].Repositories)
}

func TestPullRequests_NextWithOnlyPartyRepositoriesMakesNoSoloClaim(t *testing.T) {
	fixture := newPullRequestsFixture()
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Empty(t, fixture.deliveries.claims)
	assert.Len(t, fixture.deliveries.partyClaims, 1)
}

func TestPullRequests_NextOwnSubscriptionOverridesAll(t *testing.T) {
	testCases := []struct {
		name      string
		ownType   domain.SubscriptionType
		allType   domain.SubscriptionType
		wantSolo  []string
		wantParty []string
	}{
		{name: "own solo in a party of all", ownType: domain.SubscriptionTypeSolo, allType: domain.SubscriptionTypeParty, wantSolo: []string{"acme/api"}, wantParty: []string{"acme/web"}},
		{name: "own party in a solo of all", ownType: domain.SubscriptionTypeParty, allType: domain.SubscriptionTypeSolo, wantSolo: []string{"acme/web"}, wantParty: []string{"acme/api"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture()
			fixture.subscriptions.seedOfType(testCase.allType, "*")
			fixture.subscriptions.seedOfType(testCase.ownType, "acme/api")
			fixture.pullRequests.repositories = []string{"acme/api", "acme/web"}

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			require.Len(t, fixture.deliveries.claims, 1)
			require.Len(t, fixture.deliveries.partyClaims, 1)
			assert.Equal(t, testCase.wantSolo, fixture.deliveries.claims[0].Repositories)
			assert.Equal(t, testCase.wantParty, fixture.deliveries.partyClaims[0].Repositories)
		})
	}
}

func TestPullRequests_NextMergesInDeliveryOrder(t *testing.T) {
	early := now.Add(-2 * time.Hour)
	late := now.Add(-time.Hour)
	fixture := newPullRequestsFixture("acme/api")
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
	fixture.deliveries.claimed = []domain.PullRequest{
		{Repository: "acme/api", Number: 7, UpdatedAt: late},
		{Repository: "acme/api", Number: 3, UpdatedAt: late},
		{Repository: "acme/api", Number: 9, UpdatedAt: early},
	}
	fixture.deliveries.partyResult = domain.PartyClaimResult{Delivered: []domain.PullRequest{
		{Repository: "acme/web", Number: 1, UpdatedAt: late},
		{Repository: "acme/web", Number: 2, UpdatedAt: early},
	}}

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []domain.PullRequestKey{
		{Repository: "acme/api", Number: 9},
		{Repository: "acme/web", Number: 2},
		{Repository: "acme/api", Number: 3},
		{Repository: "acme/api", Number: 7},
		{Repository: "acme/web", Number: 1},
	}, pullRequestKeys(delivered))
}

func TestPullRequests_NextLogs(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		fixture := newPullRequestsFixture("acme/api")
		fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
		fixture.deliveries.claimed = []domain.PullRequest{{Repository: "acme/api", Number: 1}, {Repository: "acme/api", Number: 2}}
		fixture.deliveries.partyResult = domain.PartyClaimResult{Delivered: []domain.PullRequest{{Repository: "acme/web", Number: 3}}}

		_, err := fixture.useCase.Next(t.Context(), subscriber)

		require.NoError(t, err)
		assert.Contains(t, fixture.logs.String(), `level=INFO msg="feed pull requests delivered" user=alice token_id=`+tokenID+" count=3 party=1\n")
	})

	t.Run("nothing delivered or held", func(t *testing.T) {
		fixture := newPullRequestsFixture("acme/api")
		fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")

		_, err := fixture.useCase.Next(t.Context(), subscriber)

		require.NoError(t, err)
		assert.NotContains(t, fixture.logs.String(), "feed pull requests delivered")
		assert.NotContains(t, fixture.logs.String(), "feed party pull requests held")
	})
}

func TestPullRequests_NextLogsHeldPartyPullRequests(t *testing.T) {
	testCases := []struct {
		name     string
		taken    int
		waiting  int
		wantLine string
	}{
		{name: "taken and waiting", taken: 1, waiting: 2, wantLine: `level=DEBUG msg="feed party pull requests held" token_id=` + tokenID + " taken=1 waiting=2\n"},
		{name: "only taken", taken: 1, wantLine: `level=DEBUG msg="feed party pull requests held" token_id=` + tokenID + " taken=1 waiting=0\n"},
		{name: "only waiting", waiting: 1, wantLine: `level=DEBUG msg="feed party pull requests held" token_id=` + tokenID + " taken=0 waiting=1\n"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture()
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
			fixture.deliveries.partyResult = domain.PartyClaimResult{Taken: testCase.taken, Waiting: testCase.waiting}

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			assert.Contains(t, fixture.logs.String(), testCase.wantLine)
		})
	}
}

func TestPullRequests_NextRecordsTheFetchAfterClaiming(t *testing.T) {
	fixture := newPullRequestsFixture("acme/api")
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []string{"claim", "claim party", "record fetch"}, fixture.calls.calls)
	assert.Equal(t, []fetchRecord{{tokenID: tokenID, fetchedAt: now}}, fixture.fetches.records)
}

func TestPullRequests_NextClaimErrorRecordsNoFetch(t *testing.T) {
	errClaim := errors.New("database is locked")
	testCases := []struct {
		name      string
		claimErr  error
		partyErr  error
		wantCalls []string
	}{
		{name: "solo claim fails", claimErr: errClaim, wantCalls: []string{"claim"}},
		{name: "party claim fails", partyErr: errClaim, wantCalls: []string{"claim", "claim party"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture("acme/api")
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
			fixture.deliveries.claimErr = testCase.claimErr
			fixture.deliveries.partyErr = testCase.partyErr

			delivered, err := fixture.useCase.Next(t.Context(), subscriber)

			require.ErrorIs(t, err, errClaim)
			assert.Nil(t, delivered)
			assert.Equal(t, testCase.wantCalls, fixture.calls.calls)
			assert.Empty(t, fixture.fetches.records)
		})
	}
}

func TestPullRequests_NextReturnsFetchError(t *testing.T) {
	errFetch := errors.New("database is locked")
	fixture := newPullRequestsFixture("acme/api")
	fixture.fetches.err = errFetch

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.ErrorIs(t, err, errFetch)
	assert.Nil(t, delivered)
}

func TestPullRequests_Since(t *testing.T) {
	since := time.Date(2026, 10, 28, 11, 0, 0, 0, time.FixedZone("plus2", 2*60*60))

	t.Run("resolves repositories and never claims", func(t *testing.T) {
		fixture := newPullRequestsFixture("*", "old/gone")
		fixture.pullRequests.repositories = []string{"acme/api", "acme/new", "old/gone"}
		fixture.pullRequests.changed = []domain.PullRequest{{Number: 5}}

		changed, err := fixture.useCase.Since(t.Context(), subscriber, since)

		require.NoError(t, err)
		assert.Len(t, changed, 1)
		require.Len(t, fixture.pullRequests.changedCalls, 1)
		call := fixture.pullRequests.changedCalls[0]
		assert.Equal(t, tokenID, call.TokenID)
		assert.ElementsMatch(t, []string{"acme/api", "acme/new"}, call.Repositories)
		assert.Equal(t, time.UTC, call.Since.Location())
		assert.True(t, since.Equal(call.Since))
		assert.Empty(t, fixture.pullRequests.receivedCalls)
		assert.Empty(t, fixture.deliveries.claims)
		assert.Empty(t, fixture.deliveries.partyClaims)
		assert.Empty(t, fixture.fetches.records)
	})

	t.Run("nothing resolves", func(t *testing.T) {
		fixture := newPullRequestsFixture("old/gone")

		changed, err := fixture.useCase.Since(t.Context(), subscriber, since)

		require.NoError(t, err)
		assert.Empty(t, changed)
		assert.Empty(t, fixture.pullRequests.changedCalls)
		assert.Empty(t, fixture.pullRequests.receivedCalls)
	})
}

func TestPullRequests_SinceOnPartyRepositories(t *testing.T) {
	since := time.Date(2026, 11, 2, 11, 0, 0, 0, time.FixedZone("plus2", 2*60*60))
	early := now.Add(-2 * time.Hour)
	late := now.Add(-time.Hour)
	fixture := newPullRequestsFixture("acme/api")
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "acme/web")
	fixture.pullRequests.changed = []domain.PullRequest{{Repository: "acme/api", Number: 2, UpdatedAt: late}}
	fixture.pullRequests.received = []domain.PullRequest{
		{Repository: "acme/web", Number: 1, UpdatedAt: late},
		{Repository: "acme/web", Number: 5, UpdatedAt: early},
	}

	changed, err := fixture.useCase.Since(t.Context(), subscriber, since)

	require.NoError(t, err)
	assert.Equal(t, []domain.PullRequestKey{
		{Repository: "acme/web", Number: 5},
		{Repository: "acme/api", Number: 2},
		{Repository: "acme/web", Number: 1},
	}, pullRequestKeys(changed))
	require.Len(t, fixture.pullRequests.changedCalls, 1)
	assert.Equal(t, []string{"acme/api"}, fixture.pullRequests.changedCalls[0].Repositories)
	require.Len(t, fixture.pullRequests.receivedCalls, 1)
	received := fixture.pullRequests.receivedCalls[0]
	assert.Equal(t, tokenID, received.TokenID)
	assert.Equal(t, []string{"acme/web"}, received.Repositories)
	assert.Equal(t, time.UTC, received.Since.Location())
	assert.True(t, since.Equal(received.Since))
	assert.Empty(t, fixture.fetches.records, "a since read is not a fetch")
	assert.Empty(t, fixture.deliveries.claims)
	assert.Empty(t, fixture.deliveries.partyClaims)
}

func TestPullRequests_NextRunsTargetsBetweenSoloAndParty(t *testing.T) {
	fixture := newPullRequestsFixture(apiRepository)
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, webRepository)
	fixture.addTarget(domain.SubscriptionTargetAuthor)

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []string{"claim", "claim author", "claim party", "record fetch"}, fixture.calls.calls)
}

func TestPullRequests_NextRunsTargetsInTargetOrder(t *testing.T) {
	fixture := newPullRequestsFixture()
	fixture.addTarget("team")
	fixture.addTarget(domain.SubscriptionTargetAuthor)

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []string{"claim author", "claim team", "record fetch"}, fixture.calls.calls)
}

func TestPullRequests_NextDeliversTargetPullRequests(t *testing.T) {
	early := now.Add(-2 * time.Hour)
	late := now.Add(-time.Hour)
	fixture := newPullRequestsFixture()
	fixture.pullRequests.repositories = []string{apiRepository, webRepository}
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)
	author.claimed = []domain.PullRequest{
		{Repository: webRepository, Number: 8, UpdatedAt: late},
		{Repository: apiRepository, Number: 4, UpdatedAt: early},
	}

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []domain.PullRequestKey{{Repository: apiRepository, Number: 4}, {Repository: webRepository, Number: 8}}, pullRequestKeys(delivered))
	require.Len(t, author.claims, 1)
	assert.Equal(t, tokenID, author.claims[0].TokenID)
	assert.Equal(t, now, author.claims[0].DeliveredAt)
	assert.Equal(t, []string{apiRepository, webRepository}, author.claims[0].StoredRepositories)
	assert.Empty(t, author.claims[0].ExcludedRepositories)
	assert.Empty(t, fixture.deliveries.claims, "a token with only author subscriptions makes no repository claim")
	assert.Equal(t, []fetchRecord{{tokenID: tokenID, fetchedAt: now}}, fixture.fetches.records)
}

func TestPullRequests_NextPassesThePartyRepositoriesAsExcluded(t *testing.T) {
	testCases := []struct {
		name         string
		solo         []string
		party        []string
		stored       []string
		wantExcluded []string
	}{
		{name: "direct party", solo: []string{apiRepository}, party: []string{webRepository}, wantExcluded: []string{webRepository}},
		{name: "all of type party", party: []string{"*"}, stored: []string{apiRepository, webRepository, libRepository}, wantExcluded: []string{apiRepository, webRepository, libRepository}},
		{name: "own solo in a party of all", solo: []string{apiRepository}, party: []string{"*"}, stored: []string{apiRepository, webRepository}, wantExcluded: []string{webRepository}},
		{name: "own party in a solo of all", solo: []string{"*"}, party: []string{webRepository}, stored: []string{apiRepository, webRepository}, wantExcluded: []string{webRepository}},
		{name: "unconfigured party repository", party: []string{unconfiguredRepository}},
		{name: "only solo", solo: []string{apiRepository, "*"}, stored: []string{webRepository}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture(testCase.solo...)
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, testCase.party...)
			fixture.pullRequests.repositories = testCase.stored
			author := fixture.addTarget(domain.SubscriptionTargetAuthor)

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			require.Len(t, author.claims, 1)
			assert.ElementsMatch(t, testCase.wantExcluded, author.claims[0].ExcludedRepositories)
		})
	}
}

func TestPullRequests_NextUsesOneRepositorySnapshotForTargets(t *testing.T) {
	fixture := newPullRequestsFixture()
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "*")
	fixture.pullRequests.repositories = []string{apiRepository}
	fixture.pullRequests.laterRepositories = []string{apiRepository, newRepository}
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)

	_, err := fixture.useCase.Next(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, 1, fixture.pullRequests.repositoryReads)
	require.Len(t, author.claims, 1)
	assert.Equal(t, []string{apiRepository}, author.claims[0].StoredRepositories, "a repository stored after the snapshot waits for the next fetch")
	assert.Equal(t, []string{apiRepository}, author.claims[0].ExcludedRepositories)
}

func TestPullRequests_NextReadsStoredRepositoriesOnlyWhenNeeded(t *testing.T) {
	testCases := []struct {
		name       string
		withTarget bool
		wantReads  int
	}{
		{name: "no target and no all subscription", wantReads: 0},
		{name: "a target", withTarget: true, wantReads: 1},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture(apiRepository)
			if testCase.withTarget {
				fixture.addTarget(domain.SubscriptionTargetAuthor)
			}

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			assert.Equal(t, testCase.wantReads, fixture.pullRequests.repositoryReads)
		})
	}
}

func TestPullRequests_NextReturnsStoredRepositoriesError(t *testing.T) {
	errStore := errors.New("database is locked")
	fixture := newPullRequestsFixture(apiRepository)
	fixture.pullRequests.repositoryErr = errStore
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.ErrorIs(t, err, errStore)
	assert.EqualError(t, err, "list stored repositories: database is locked")
	assert.Nil(t, delivered)
	assert.Empty(t, author.claims)
	assert.Empty(t, fixture.calls.calls)
}

func TestPullRequests_NextLogsTheAuthorCount(t *testing.T) {
	testCases := []struct {
		name          string
		solo          []domain.PullRequest
		authors       []domain.PullRequest
		party         []domain.PullRequest
		wantLogFields string
	}{
		{
			name:          "every claim delivers",
			solo:          []domain.PullRequest{{Repository: apiRepository, Number: 1}},
			authors:       []domain.PullRequest{{Repository: libRepository, Number: 2}, {Repository: libRepository, Number: 3}},
			party:         []domain.PullRequest{{Repository: webRepository, Number: 4}, {Repository: webRepository, Number: 5}, {Repository: webRepository, Number: 6}},
			wantLogFields: "count=6 party=3 author=2\n",
		},
		{
			name:          "only authors deliver",
			authors:       []domain.PullRequest{{Repository: libRepository, Number: 2}, {Repository: libRepository, Number: 3}},
			wantLogFields: "count=2 party=0 author=2\n",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture(apiRepository)
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, webRepository)
			fixture.deliveries.claimed = testCase.solo
			fixture.deliveries.partyResult = domain.PartyClaimResult{Delivered: testCase.party}
			author := fixture.addTarget(domain.SubscriptionTargetAuthor)
			author.claimed = testCase.authors

			_, err := fixture.useCase.Next(t.Context(), subscriber)

			require.NoError(t, err)
			assert.Contains(t, fixture.logs.String(), `level=INFO msg="feed pull requests delivered" user=alice token_id=`+tokenID+" "+testCase.wantLogFields)
		})
	}
}

func TestPullRequests_NextTargetErrorStopsBeforePartyAndFetch(t *testing.T) {
	errClaim := errors.New("author target: database is locked")
	fixture := newPullRequestsFixture(apiRepository)
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, webRepository)
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)
	author.claimErr = errClaim

	delivered, err := fixture.useCase.Next(t.Context(), subscriber)

	require.ErrorIs(t, err, errClaim)
	assert.EqualError(t, err, "author target: database is locked", "the target names itself, so the error has no second prefix")
	assert.Nil(t, delivered)
	assert.Equal(t, []string{"claim", "claim author"}, fixture.calls.calls)
	assert.Empty(t, fixture.fetches.records)
}

func TestPullRequests_SinceAddsTargetsWithoutDuplicates(t *testing.T) {
	since := now.Add(-3 * time.Hour)
	early := now.Add(-2 * time.Hour)
	late := now.Add(-time.Hour)
	fixture := newPullRequestsFixture(apiRepository)
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, webRepository)
	fixture.pullRequests.changed = []domain.PullRequest{{Repository: apiRepository, Number: 1, UpdatedAt: late}}
	fixture.pullRequests.received = []domain.PullRequest{{Repository: webRepository, Number: 2, UpdatedAt: late}}
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)
	author.changed = []domain.PullRequest{
		{Repository: apiRepository, Number: 1, UpdatedAt: late},
		{Repository: apiRepository, Number: 3, UpdatedAt: late},
		{Repository: libRepository, Number: 1, UpdatedAt: early},
	}

	changed, err := fixture.useCase.Since(t.Context(), subscriber, since)

	require.NoError(t, err)
	assert.Equal(t, []domain.PullRequestKey{
		{Repository: libRepository, Number: 1},
		{Repository: apiRepository, Number: 1},
		{Repository: apiRepository, Number: 3},
		{Repository: webRepository, Number: 2},
	}, pullRequestKeys(changed))
}

func TestPullRequests_SinceExcludesPartyRepositoriesFromTargets(t *testing.T) {
	since := time.Date(2026, 11, 2, 11, 0, 0, 0, time.FixedZone("plus2", 2*60*60))
	testCases := []struct {
		name         string
		solo         []string
		party        []string
		stored       []string
		wantExcluded []string
	}{
		{name: "direct party", solo: []string{apiRepository}, party: []string{webRepository}, wantExcluded: []string{webRepository}},
		{name: "all of type party", solo: []string{apiRepository}, party: []string{"*"}, stored: []string{apiRepository, webRepository, libRepository}, wantExcluded: []string{webRepository, libRepository}},
		{name: "no subscriptions"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newPullRequestsFixture(testCase.solo...)
			fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, testCase.party...)
			fixture.pullRequests.repositories = testCase.stored
			author := fixture.addTarget(domain.SubscriptionTargetAuthor)

			_, err := fixture.useCase.Since(t.Context(), subscriber, since)

			require.NoError(t, err)
			require.Len(t, author.sinceQueries, 1)
			query := author.sinceQueries[0]
			assert.Equal(t, tokenID, query.TokenID)
			assert.Equal(t, time.UTC, query.Since.Location())
			assert.True(t, since.Equal(query.Since))
			assert.ElementsMatch(t, testCase.wantExcluded, query.ExcludedRepositories)
			assert.Empty(t, author.claims, "a since read never claims")
		})
	}
}

func TestPullRequests_SinceUsesOneRepositorySnapshotForTargets(t *testing.T) {
	fixture := newPullRequestsFixture()
	fixture.subscriptions.seedOfType(domain.SubscriptionTypeParty, "*")
	fixture.pullRequests.repositories = []string{apiRepository}
	fixture.pullRequests.laterRepositories = []string{apiRepository, newRepository}
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)

	_, err := fixture.useCase.Since(t.Context(), subscriber, now)

	require.NoError(t, err)
	assert.Equal(t, 1, fixture.pullRequests.repositoryReads)
	require.Len(t, author.sinceQueries, 1)
	assert.Equal(t, []string{apiRepository}, author.sinceQueries[0].StoredRepositories)
	assert.Equal(t, []string{apiRepository}, author.sinceQueries[0].ExcludedRepositories)
}

func TestPullRequests_SinceReturnsTargetError(t *testing.T) {
	errSince := errors.New("author target: database is locked")
	fixture := newPullRequestsFixture(apiRepository)
	author := fixture.addTarget(domain.SubscriptionTargetAuthor)
	author.sinceErr = errSince

	changed, err := fixture.useCase.Since(t.Context(), subscriber, now)

	require.ErrorIs(t, err, errSince)
	assert.EqualError(t, err, "author target: database is locked", "the target names itself, so the error has no second prefix")
	assert.Nil(t, changed)
}
