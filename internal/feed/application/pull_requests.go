package application

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

// PullRequests implements domain.PullRequests.
type PullRequests struct {
	subscriptions domain.SubscriptionStore
	targets       []domain.TargetFeed
	pullRequests  domain.PullRequestStore
	deliveries    domain.DeliveryStore
	fetches       domain.FetchStore
	catalog       domain.RepositoryCatalog
	clock         domain.Clock
	logger        *slog.Logger
}

var _ domain.PullRequests = (*PullRequests)(nil)

// NewPullRequests builds PullRequests.
func NewPullRequests(params domain.PullRequestsParams) *PullRequests {
	targets := slices.Clone(params.Targets)
	slices.SortFunc(targets, func(left, right domain.TargetFeed) int {
		return cmp.Compare(left.Target(), right.Target())
	})
	return &PullRequests{
		subscriptions: params.Subscriptions,
		targets:       targets,
		pullRequests:  params.PullRequests,
		deliveries:    params.Deliveries,
		fetches:       params.Fetches,
		catalog:       params.Catalog,
		clock:         params.Clock,
		logger:        params.Logger,
	}
}

type subscribedRepositories struct {
	solo   []string
	party  []string
	stored []string
}

type targetDelivery struct {
	target    domain.SubscriptionTarget
	delivered []domain.PullRequest
}

// Next implements domain.PullRequests.
func (feed *PullRequests) Next(ctx context.Context, subscriber domain.Subscriber) ([]domain.PullRequest, error) {
	now := feed.clock.Now().UTC()
	repositories, err := feed.resolveRepositories(ctx, subscriber)
	if err != nil {
		return nil, err
	}
	solo, err := feed.claimSolo(ctx, subscriber, repositories.solo, now)
	if err != nil {
		return nil, err
	}
	targeted, err := feed.claimTargets(ctx, subscriber, repositories, now)
	if err != nil {
		return nil, err
	}
	party, err := feed.claimParty(ctx, subscriber, repositories.party, now)
	if err != nil {
		return nil, err
	}
	if err := feed.recordFetch(ctx, subscriber, now); err != nil {
		return nil, err
	}
	feed.logDelivery(ctx, subscriber, solo, targeted, party)
	delivered := [][]domain.PullRequest{solo, party.Delivered}
	for _, delivery := range targeted {
		delivered = append(delivered, delivery.delivered)
	}
	return inDeliveryOrder(delivered...), nil
}

func (feed *PullRequests) claimTargets(ctx context.Context, subscriber domain.Subscriber, repositories subscribedRepositories, now time.Time) ([]targetDelivery, error) {
	deliveries := make([]targetDelivery, 0, len(feed.targets))
	for _, target := range feed.targets {
		delivered, err := target.Claim(ctx, domain.TargetClaim{
			TokenID:              subscriber.TokenID,
			DeliveredAt:          now,
			StoredRepositories:   repositories.stored,
			ExcludedRepositories: repositories.party,
		})
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, targetDelivery{target: target.Target(), delivered: delivered})
	}
	return deliveries, nil
}

func (feed *PullRequests) claimSolo(ctx context.Context, subscriber domain.Subscriber, repositories []string, now time.Time) ([]domain.PullRequest, error) {
	if len(repositories) == 0 {
		return nil, nil
	}
	delivered, err := feed.deliveries.Claim(ctx, domain.Claim{
		TokenID:      subscriber.TokenID,
		Repositories: repositories,
		DeliveredAt:  now,
	})
	if err != nil {
		return nil, fmt.Errorf("claim pull requests: %w", err)
	}
	return delivered, nil
}

func (feed *PullRequests) claimParty(ctx context.Context, subscriber domain.Subscriber, repositories []string, now time.Time) (domain.PartyClaimResult, error) {
	if len(repositories) == 0 {
		return domain.PartyClaimResult{}, nil
	}
	result, err := feed.deliveries.ClaimParty(ctx, domain.PartyClaim{
		TokenID:      subscriber.TokenID,
		Repositories: repositories,
		DeliveredAt:  now,
		Day:          domain.LoadDay(now),
		ActiveSince:  now.Add(-domain.AwayAfter),
	})
	if err != nil {
		return domain.PartyClaimResult{}, fmt.Errorf("claim party pull requests: %w", err)
	}
	return result, nil
}

func (feed *PullRequests) recordFetch(ctx context.Context, subscriber domain.Subscriber, now time.Time) error {
	if err := feed.fetches.Record(ctx, subscriber.TokenID, now); err != nil {
		return fmt.Errorf("record fetch: %w", err)
	}
	return nil
}

func (feed *PullRequests) logDelivery(ctx context.Context, subscriber domain.Subscriber, solo []domain.PullRequest, targeted []targetDelivery, party domain.PartyClaimResult) {
	count := len(solo) + len(party.Delivered)
	targetCounts := make([]any, 0, 2*len(targeted))
	for _, delivery := range targeted {
		count += len(delivery.delivered)
		targetCounts = append(targetCounts, string(delivery.target), len(delivery.delivered))
	}
	if count > 0 {
		fields := append([]any{"user", subscriber.User, "token_id", subscriber.TokenID, "count", count, "party", len(party.Delivered)}, targetCounts...)
		feed.logger.InfoContext(ctx, "feed pull requests delivered", fields...)
	}
	if party.Taken > 0 || party.Waiting > 0 {
		feed.logger.DebugContext(ctx, "feed party pull requests held",
			"token_id", subscriber.TokenID, "taken", party.Taken, "waiting", party.Waiting)
	}
}

// Since implements domain.PullRequests.
func (feed *PullRequests) Since(ctx context.Context, subscriber domain.Subscriber, since time.Time) ([]domain.PullRequest, error) {
	repositories, err := feed.resolveRepositories(ctx, subscriber)
	if err != nil {
		return nil, err
	}
	since = since.UTC()
	var changed, received []domain.PullRequest
	if len(repositories.solo) > 0 {
		changed, err = feed.pullRequests.ChangedSince(ctx, domain.SinceQuery{
			TokenID:      subscriber.TokenID,
			Repositories: repositories.solo,
			Since:        since,
		})
		if err != nil {
			return nil, fmt.Errorf("pull requests changed since: %w", err)
		}
	}
	if len(repositories.party) > 0 {
		received, err = feed.pullRequests.ReceivedSince(ctx, domain.SinceQuery{
			TokenID:      subscriber.TokenID,
			Repositories: repositories.party,
			Since:        since,
		})
		if err != nil {
			return nil, fmt.Errorf("pull requests received since: %w", err)
		}
	}
	targeted, err := feed.targetsSince(ctx, subscriber, repositories, since)
	if err != nil {
		return nil, err
	}
	return inDeliveryOrder(withoutDuplicates(changed, received, targeted)), nil
}

func (feed *PullRequests) targetsSince(ctx context.Context, subscriber domain.Subscriber, repositories subscribedRepositories, since time.Time) ([]domain.PullRequest, error) {
	var changed []domain.PullRequest
	for _, target := range feed.targets {
		targetChanged, err := target.Since(ctx, domain.TargetSinceQuery{
			TokenID:              subscriber.TokenID,
			Since:                since,
			StoredRepositories:   repositories.stored,
			ExcludedRepositories: repositories.party,
		})
		if err != nil {
			return nil, err
		}
		changed = append(changed, targetChanged...)
	}
	return changed, nil
}

func (feed *PullRequests) resolveRepositories(ctx context.Context, subscriber domain.Subscriber) (subscribedRepositories, error) {
	subscribed, err := feed.subscriptions.List(ctx, subscriber.TokenID)
	if err != nil {
		return subscribedRepositories{}, fmt.Errorf("list subscriptions: %w", err)
	}
	var repositories subscribedRepositories
	followsAll := false
	var allRepositoriesType domain.SubscriptionType
	for _, subscription := range subscribed {
		if subscription.Repository == domain.AllRepositories {
			followsAll = true
			allRepositoriesType = subscription.Type
			continue
		}
		repositories.add(subscription.Repository, subscription.Type)
	}
	var stored []string
	if followsAll || len(feed.targets) > 0 {
		stored, err = feed.pullRequests.Repositories(ctx)
		if err != nil {
			return subscribedRepositories{}, fmt.Errorf("list stored repositories: %w", err)
		}
	}
	if followsAll {
		for _, repository := range stored {
			if !repositories.contains(repository) {
				repositories.add(repository, allRepositoriesType)
			}
		}
	}
	return subscribedRepositories{
		solo:   feed.catalog.Configured(repositories.solo),
		party:  feed.catalog.Configured(repositories.party),
		stored: stored,
	}, nil
}

func (repositories *subscribedRepositories) add(repository string, subscriptionType domain.SubscriptionType) {
	if subscriptionType == domain.SubscriptionTypeParty {
		repositories.party = append(repositories.party, repository)
		return
	}
	repositories.solo = append(repositories.solo, repository)
}

func (repositories *subscribedRepositories) contains(repository string) bool {
	return slices.Contains(repositories.solo, repository) || slices.Contains(repositories.party, repository)
}

func withoutDuplicates(groups ...[]domain.PullRequest) []domain.PullRequest {
	seen := map[domain.PullRequestKey]bool{}
	var unique []domain.PullRequest
	for _, group := range groups {
		for _, pullRequest := range group {
			key := domain.PullRequestKey{Repository: pullRequest.Repository, Number: pullRequest.Number}
			if seen[key] {
				continue
			}
			seen[key] = true
			unique = append(unique, pullRequest)
		}
	}
	return unique
}

func inDeliveryOrder(groups ...[]domain.PullRequest) []domain.PullRequest {
	size := 0
	for _, group := range groups {
		size += len(group)
	}
	merged := make([]domain.PullRequest, 0, size)
	for _, group := range groups {
		merged = append(merged, group...)
	}
	slices.SortFunc(merged, func(left, right domain.PullRequest) int {
		return cmp.Or(
			left.UpdatedAt.Compare(right.UpdatedAt),
			cmp.Compare(left.Repository, right.Repository),
			cmp.Compare(left.Number, right.Number),
		)
	})
	return merged
}
