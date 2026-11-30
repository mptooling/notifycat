package infrastructure_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
	"github.com/mptooling/notifycat/internal/platform/persistence"
)

func authoredPullRequest(repository string, number int, authorID string) domain.PullRequest {
	pullRequest := fullPullRequest()
	pullRequest.Repository = repository
	pullRequest.Number = number
	pullRequest.AuthorID = authorID
	return pullRequest
}

func TestAuthorSubscriptionRepo_AddAndList(t *testing.T) {
	repo := infrastructure.NewAuthorSubscriptionRepo(persistence.NewFeedAuthorSubscriptions(newFeedDB(t)))
	ctx := context.Background()
	offset := time.FixedZone("plus2", 2*60*60)
	createdAt := repoBaseTime.In(offset)

	added, addErr := repo.Add(ctx, domain.NewAuthorSubscriptions{TokenID: "t1", AuthorIDs: []string{"a1", "a2"}, CreatedAt: createdAt})
	listed, listErr := repo.List(ctx, "t1")
	otherTokenListed, otherErr := repo.List(ctx, "t2")

	require.NoError(t, addErr)
	require.NoError(t, listErr)
	require.NoError(t, otherErr)
	assert.Equal(t, 2, added)
	require.Len(t, listed, 2)
	assert.Equal(t, "a1", listed[0].AuthorID)
	assert.Equal(t, "a2", listed[1].AuthorID)
	for _, subscription := range listed {
		assert.Equal(t, "t1", subscription.TokenID)
		assert.Positive(t, subscription.ID)
		assert.True(t, repoBaseTime.Equal(subscription.CreatedAt))
		assert.Equal(t, time.UTC, subscription.CreatedAt.Location(), "the stored time is read back in UTC")
	}
	assert.Empty(t, otherTokenListed, "the list is the token's own")
}

func TestAuthorSubscriptionRepo_AddSkipsAnAuthorAlreadyFollowed(t *testing.T) {
	repo := infrastructure.NewAuthorSubscriptionRepo(persistence.NewFeedAuthorSubscriptions(newFeedDB(t)))
	ctx := context.Background()
	_, firstErr := repo.Add(ctx, domain.NewAuthorSubscriptions{TokenID: "t1", AuthorIDs: []string{"a1"}, CreatedAt: repoBaseTime})
	require.NoError(t, firstErr)

	added, err := repo.Add(ctx, domain.NewAuthorSubscriptions{TokenID: "t1", AuthorIDs: []string{"a1", "a2"}, CreatedAt: repoBaseTime})

	require.NoError(t, err)
	assert.Equal(t, 1, added, "only the new author counts")
}

func TestAuthorSubscriptionRepo_DeleteReturnsTheRemovedSubscription(t *testing.T) {
	repo := infrastructure.NewAuthorSubscriptionRepo(persistence.NewFeedAuthorSubscriptions(newFeedDB(t)))
	ctx := context.Background()
	_, addErr := repo.Add(ctx, domain.NewAuthorSubscriptions{TokenID: "t1", AuthorIDs: []string{"a1", "a2"}, CreatedAt: repoBaseTime})
	require.NoError(t, addErr)
	listed, listErr := repo.List(ctx, "t1")
	require.NoError(t, listErr)
	require.Len(t, listed, 2)

	removed, err := repo.Delete(ctx, "t1", listed[1].ID)
	remaining, remainingErr := repo.List(ctx, "t1")

	require.NoError(t, err)
	require.NoError(t, remainingErr)
	assert.Equal(t, listed[1], removed)
	assert.Equal(t, []domain.AuthorSubscription{listed[0]}, remaining)
}

func TestAuthorSubscriptionRepo_DeleteOfAnotherTokenIsNotFound(t *testing.T) {
	db := newFeedDB(t)
	addToken(t, db, "t2")
	repo := infrastructure.NewAuthorSubscriptionRepo(persistence.NewFeedAuthorSubscriptions(db))
	ctx := context.Background()
	_, addErr := repo.Add(ctx, domain.NewAuthorSubscriptions{TokenID: "t1", AuthorIDs: []string{"a1"}, CreatedAt: repoBaseTime})
	require.NoError(t, addErr)
	listed, listErr := repo.List(ctx, "t1")
	require.NoError(t, listErr)
	require.Len(t, listed, 1)

	_, err := repo.Delete(ctx, "t2", listed[0].ID)
	stillListed, stillErr := repo.List(ctx, "t1")

	require.ErrorIs(t, err, domain.ErrSubscriptionNotFound)
	require.NoError(t, stillErr)
	assert.Len(t, stillListed, 1, "another token cannot remove the subscription")
}

func TestDeliveryRepo_ClaimAuthorsMapsRows(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	pullRequests := infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db))
	for _, pullRequest := range []domain.PullRequest{
		authoredPullRequest("acme/api", 1, "a1"),
		authoredPullRequest("acme/api", 2, "a2"),
		authoredPullRequest("acme/web", 3, "a1"),
	} {
		require.NoError(t, pullRequests.Upsert(ctx, pullRequest))
	}
	repo := infrastructure.NewDeliveryRepo(persistence.NewFeedDeliveries(db), nil)

	claimed, err := repo.ClaimAuthors(ctx, domain.AuthorClaim{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, DeliveredAt: repoBaseTime,
	})

	require.NoError(t, err)
	require.Len(t, claimed, 1, "the claim is limited to the author and the repository")
	assert.Equal(t, "acme/api", claimed[0].Repository)
	assert.Equal(t, 1, claimed[0].Number)
	assert.Equal(t, "a1", claimed[0].AuthorID)
	assert.Equal(t, "Add feed", claimed[0].Title)
}

func TestDeliveryRepo_ClaimAuthorsDeliversOncePerToken(t *testing.T) {
	db := newFeedDB(t)
	addToken(t, db, "t2")
	ctx := context.Background()
	require.NoError(t, infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db)).Upsert(ctx, authoredPullRequest("acme/api", 1, "a1")))
	repo := infrastructure.NewDeliveryRepo(persistence.NewFeedDeliveries(db), nil)
	claimFor := func(tokenID string) domain.AuthorClaim {
		return domain.AuthorClaim{TokenID: tokenID, AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, DeliveredAt: repoBaseTime}
	}

	first, firstErr := repo.ClaimAuthors(ctx, claimFor("t1"))
	again, againErr := repo.ClaimAuthors(ctx, claimFor("t1"))
	otherToken, otherErr := repo.ClaimAuthors(ctx, claimFor("t2"))

	require.NoError(t, firstErr)
	require.NoError(t, againErr)
	require.NoError(t, otherErr)
	assert.Len(t, first, 1)
	assert.Empty(t, again, "a pull request is delivered to a token once")
	assert.Len(t, otherToken, 1, "a delivery to one token does not hide the pull request from another")
}

func TestDeliveryRepo_ClaimAuthorsStoresTheDeliveryTime(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	stalePullRequest := authoredPullRequest("acme/api", 1, "a1")
	stalePullRequest.UpdatedAt = repoBaseTime.Add(-time.Hour)
	pullRequests := infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db))
	require.NoError(t, pullRequests.Upsert(ctx, stalePullRequest))
	deliveredAt := repoBaseTime
	repo := infrastructure.NewDeliveryRepo(persistence.NewFeedDeliveries(db), nil)
	_, claimErr := repo.ClaimAuthors(ctx, domain.AuthorClaim{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, DeliveredAt: deliveredAt,
	})
	require.NoError(t, claimErr)
	sinceQuery := func(since time.Time) domain.AuthorSinceQuery {
		return domain.AuthorSinceQuery{TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, Since: since}
	}

	atDelivery, atErr := pullRequests.ChangedSinceByAuthors(ctx, sinceQuery(deliveredAt))
	afterDelivery, afterErr := pullRequests.ChangedSinceByAuthors(ctx, sinceQuery(deliveredAt.Add(time.Second)))

	require.NoError(t, atErr)
	require.NoError(t, afterErr)
	assert.Len(t, atDelivery, 1, "the delivery time is the one the claim gave")
	assert.Empty(t, afterDelivery, "a stale pull request delivered before Since is not returned")
}

func TestPullRequestRepo_ChangedSinceByAuthorsMapsRows(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	repo := infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db))
	for _, pullRequest := range []domain.PullRequest{
		authoredPullRequest("acme/api", 1, "a1"),
		authoredPullRequest("acme/api", 2, "a2"),
		authoredPullRequest("acme/web", 3, "a1"),
	} {
		require.NoError(t, repo.Upsert(ctx, pullRequest))
	}

	changed, err := repo.ChangedSinceByAuthors(ctx, domain.AuthorSinceQuery{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, Since: repoBaseTime.Add(-time.Minute),
	})

	require.NoError(t, err)
	require.Len(t, changed, 1, "the query is limited to the author and the repository")
	assert.Equal(t, "acme/api", changed[0].Repository)
	assert.Equal(t, 1, changed[0].Number)
	assert.Equal(t, "a1", changed[0].AuthorID)
	assert.Equal(t, "Add feed", changed[0].Title)
}

func TestPullRequestRepo_ChangedSinceByAuthorsExcludesPullRequestsOlderThanSince(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	repo := infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db))
	recent := authoredPullRequest("acme/api", 1, "a1")
	stale := authoredPullRequest("acme/api", 2, "a1")
	stale.UpdatedAt = repoBaseTime.Add(-time.Hour)
	require.NoError(t, repo.Upsert(ctx, recent))
	require.NoError(t, repo.Upsert(ctx, stale))

	changed, err := repo.ChangedSinceByAuthors(ctx, domain.AuthorSinceQuery{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, Since: repoBaseTime.Add(-time.Minute),
	})

	require.NoError(t, err)
	require.Len(t, changed, 1)
	assert.Equal(t, 1, changed[0].Number, "a pull request not updated since Since and not delivered is excluded")
}

func TestPullRequestRepo_ChangedSinceByAuthorsReturnsOnlyTheTokensOwnDeliveries(t *testing.T) {
	db := newFeedDB(t)
	addToken(t, db, "t2")
	ctx := context.Background()
	repo := infrastructure.NewPullRequestRepo(persistence.NewFeedPullRequests(db))
	stale := authoredPullRequest("acme/api", 1, "a1")
	stale.UpdatedAt = repoBaseTime.Add(-time.Hour)
	require.NoError(t, repo.Upsert(ctx, stale))
	deliveries := infrastructure.NewDeliveryRepo(persistence.NewFeedDeliveries(db), nil)
	_, claimErr := deliveries.ClaimAuthors(ctx, domain.AuthorClaim{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, DeliveredAt: repoBaseTime,
	})
	require.NoError(t, claimErr)
	sinceQuery := func(tokenID string) domain.AuthorSinceQuery {
		return domain.AuthorSinceQuery{TokenID: tokenID, AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, Since: repoBaseTime.Add(-time.Minute)}
	}

	deliveredToken, ownErr := repo.ChangedSinceByAuthors(ctx, sinceQuery("t1"))
	otherToken, otherErr := repo.ChangedSinceByAuthors(ctx, sinceQuery("t2"))

	require.NoError(t, ownErr)
	require.NoError(t, otherErr)
	assert.Len(t, deliveredToken, 1, "a stale pull request delivered to the token is returned")
	assert.Empty(t, otherToken, "a delivery to another token does not count")
}

func TestAuthorSourceError_TextHasNoBody(t *testing.T) {
	err := &domain.AuthorSourceError{Organization: "acme", Reason: domain.AuthorSourceFailureForbidden, Status: 403}

	assert.EqualError(t, err, "feed: author source acme: forbidden (403)")
}

func TestUnknownAuthorsError_TextHasNoTypedValue(t *testing.T) {
	err := &domain.UnknownAuthorsError{Authors: []string{"a@b.c", "alice"}}

	assert.NotContains(t, err.Error(), "a@b.c")
	assert.NotContains(t, err.Error(), "alice")
	assert.Equal(t, "feed: unknown authors: 2 typed values match nobody", err.Error())
}

func TestAmbiguousAuthorsError_TextHasNoTypedValueOrCandidate(t *testing.T) {
	err := &domain.AmbiguousAuthorsError{Matches: []domain.AuthorMatch{
		{Query: "a@b.c", Candidates: []domain.Author{{ID: "1", Nickname: "ann", Name: "Ann Smith"}, {ID: "2", Nickname: "anna", Name: "Anna Jones"}}},
	}}

	assert.NotContains(t, err.Error(), "a@b.c")
	assert.NotContains(t, err.Error(), "Ann Smith")
	assert.NotContains(t, err.Error(), "anna")
	assert.Equal(t, "feed: ambiguous authors: 1 typed values match several people", err.Error())
}
