package application

import (
	"context"
	"fmt"
	"slices"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

// AuthorFeed implements domain.TargetFeed for author subscriptions.
type AuthorFeed struct {
	authorSubscriptions domain.AuthorSubscriptionStore
	pullRequests        domain.PullRequestStore
	deliveries          domain.DeliveryStore
	catalog             domain.RepositoryCatalog
}

var _ domain.TargetFeed = (*AuthorFeed)(nil)

type authorScope struct {
	authorIDs    []string
	repositories []string
}

func (scope authorScope) empty() bool {
	return len(scope.authorIDs) == 0 || len(scope.repositories) == 0
}

// NewAuthorFeed builds AuthorFeed.
func NewAuthorFeed(params domain.AuthorFeedParams) *AuthorFeed {
	return &AuthorFeed{
		authorSubscriptions: params.AuthorSubscriptions,
		pullRequests:        params.PullRequests,
		deliveries:          params.Deliveries,
		catalog:             params.Catalog,
	}
}

// Target implements domain.TargetFeed.
func (*AuthorFeed) Target() domain.SubscriptionTarget {
	return domain.SubscriptionTargetAuthor
}

// Claim implements domain.TargetFeed.
func (feed *AuthorFeed) Claim(ctx context.Context, claim domain.TargetClaim) ([]domain.PullRequest, error) {
	scope, err := feed.resolveScope(ctx, claim.TokenID, claim.StoredRepositories, claim.ExcludedRepositories)
	if err != nil || scope.empty() {
		return nil, err
	}
	delivered, err := feed.deliveries.ClaimAuthors(ctx, domain.AuthorClaim{
		TokenID:      claim.TokenID,
		AuthorIDs:    scope.authorIDs,
		Repositories: scope.repositories,
		DeliveredAt:  claim.DeliveredAt,
	})
	if err != nil {
		return nil, targetError(err)
	}
	return delivered, nil
}

// Since implements domain.TargetFeed.
func (feed *AuthorFeed) Since(ctx context.Context, query domain.TargetSinceQuery) ([]domain.PullRequest, error) {
	scope, err := feed.resolveScope(ctx, query.TokenID, query.StoredRepositories, query.ExcludedRepositories)
	if err != nil || scope.empty() {
		return nil, err
	}
	changed, err := feed.pullRequests.ChangedSinceByAuthors(ctx, domain.AuthorSinceQuery{
		TokenID:      query.TokenID,
		AuthorIDs:    scope.authorIDs,
		Repositories: scope.repositories,
		Since:        query.Since,
	})
	if err != nil {
		return nil, targetError(err)
	}
	return changed, nil
}

func (feed *AuthorFeed) resolveScope(ctx context.Context, tokenID string, stored, excluded []string) (authorScope, error) {
	subscriptions, err := feed.authorSubscriptions.List(ctx, tokenID)
	if err != nil {
		return authorScope{}, targetError(err)
	}
	if len(subscriptions) == 0 {
		return authorScope{}, nil
	}
	excludedSet := make(map[string]bool, len(excluded))
	for _, repository := range excluded {
		excludedSet[repository] = true
	}
	repositories := slices.DeleteFunc(slices.Clone(feed.catalog.Configured(stored)), func(repository string) bool {
		return excludedSet[repository]
	})
	authorIDs := make([]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		authorIDs = append(authorIDs, subscription.AuthorID)
	}
	return authorScope{authorIDs: authorIDs, repositories: repositories}, nil
}

func targetError(err error) error {
	return fmt.Errorf("%s target: %w", domain.SubscriptionTargetAuthor, err)
}
