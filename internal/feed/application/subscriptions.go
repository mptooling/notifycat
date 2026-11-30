package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

// Subscriptions implements domain.Subscriptions.
type Subscriptions struct {
	store   domain.SubscriptionStore
	catalog domain.RepositoryCatalog
	clock   domain.Clock
	logger  *slog.Logger
}

var _ domain.Subscriptions = (*Subscriptions)(nil)

// NewSubscriptions builds Subscriptions.
func NewSubscriptions(params domain.SubscriptionsParams) *Subscriptions {
	return &Subscriptions{store: params.Subscriptions, catalog: params.Catalog, clock: params.Clock, logger: params.Logger}
}

// List implements domain.Subscriptions.
func (subscriptions *Subscriptions) List(ctx context.Context, subscriber domain.Subscriber) (domain.SubscriptionList, error) {
	listed, err := subscriptions.store.List(ctx, subscriber.TokenID)
	if err != nil {
		return domain.SubscriptionList{}, fmt.Errorf("list subscriptions: %w", err)
	}
	return domain.SubscriptionList{Repositories: listed, Authors: []domain.AuthorSubscription{}}, nil
}

// Add implements domain.Subscriptions.
func (subscriptions *Subscriptions) Add(ctx context.Context, subscriber domain.Subscriber, request domain.SubscriptionRequest) (domain.SubscriptionList, error) {
	subscriptionType := request.Type
	if subscriptionType == "" {
		subscriptionType = domain.SubscriptionTypeSolo
	}
	if !subscriptionType.Valid() {
		return domain.SubscriptionList{}, domain.ErrInvalidType
	}
	requested := normalizeRepositories(request.Repositories)
	if len(requested) == 0 {
		return domain.SubscriptionList{}, domain.ErrNoRepositories
	}
	if unknown := subscriptions.unknownRepositories(requested); len(unknown) > 0 {
		return domain.SubscriptionList{}, &domain.UnknownRepositoriesError{Repositories: unknown}
	}
	existing, err := subscriptions.store.List(ctx, subscriber.TokenID)
	if err != nil {
		return domain.SubscriptionList{}, fmt.Errorf("list subscriptions: %w", err)
	}
	newRepositories := repositoriesNotSubscribed(requested, existing)
	if len(existing)+len(newRepositories) > domain.MaxSubscriptionsPerToken {
		return domain.SubscriptionList{}, domain.ErrTooManySubscriptions
	}
	if len(newRepositories) > 0 {
		added, err := subscriptions.store.Add(ctx, domain.NewSubscriptions{
			TokenID:      subscriber.TokenID,
			Repositories: newRepositories,
			Type:         subscriptionType,
			CreatedAt:    subscriptions.clock.Now().UTC(),
		})
		if err != nil {
			return domain.SubscriptionList{}, fmt.Errorf("add subscriptions: %w", err)
		}
		if added > 0 {
			subscriptions.logger.InfoContext(ctx, "feed subscriptions added", "user", subscriber.User, "token_id", subscriber.TokenID, "count", added)
		}
	}
	return subscriptions.List(ctx, subscriber)
}

// ChangeType implements domain.Subscriptions.
func (subscriptions *Subscriptions) ChangeType(ctx context.Context, subscriber domain.Subscriber, change domain.TypeChange) (domain.SubscriptionList, error) {
	if !change.Type.Valid() {
		return domain.SubscriptionList{}, domain.ErrInvalidType
	}
	if change.Repositories != nil {
		change.Repositories = normalizeRepositories(change.Repositories)
		if len(change.Repositories) == 0 {
			return domain.SubscriptionList{}, domain.ErrNoRepositories
		}
		existing, err := subscriptions.store.List(ctx, subscriber.TokenID)
		if err != nil {
			return domain.SubscriptionList{}, fmt.Errorf("list subscriptions: %w", err)
		}
		if missing := repositoriesNotSubscribed(change.Repositories, existing); len(missing) > 0 {
			slices.Sort(missing)
			return domain.SubscriptionList{}, &domain.NotSubscribedError{Repositories: missing}
		}
	}
	changed, err := subscriptions.store.SetType(ctx, subscriber.TokenID, change)
	if err != nil {
		return domain.SubscriptionList{}, fmt.Errorf("change subscription type: %w", err)
	}
	if changed > 0 {
		subscriptions.logger.InfoContext(ctx, "feed subscriptions changed", "user", subscriber.User, "token_id", subscriber.TokenID, "type", string(change.Type), "count", changed)
	}
	return subscriptions.List(ctx, subscriber)
}

// Remove implements domain.Subscriptions.
func (subscriptions *Subscriptions) Remove(ctx context.Context, subscriber domain.Subscriber, id int64) error {
	removed, err := subscriptions.store.Delete(ctx, subscriber.TokenID, id)
	if err != nil {
		return fmt.Errorf("delete subscription: %w", err)
	}
	subscriptions.logger.InfoContext(ctx, "feed subscription removed", "user", subscriber.User, "token_id", subscriber.TokenID, "repository", removed.Repository)
	return nil
}

// RemoveAuthor implements domain.Subscriptions.
func (subscriptions *Subscriptions) RemoveAuthor(_ context.Context, _ domain.Subscriber, _ int64) error {
	return errors.New("remove author subscription: not implemented")
}

// Available implements domain.Subscriptions.
func (subscriptions *Subscriptions) Available() domain.ConfiguredRepositories {
	return subscriptions.catalog.List()
}

func (subscriptions *Subscriptions) unknownRepositories(repositories []string) []string {
	var unknown []string
	for _, repository := range repositories {
		if repository != domain.AllRepositories && !subscriptions.catalog.IsConfigured(repository) {
			unknown = append(unknown, repository)
		}
	}
	slices.Sort(unknown)
	return unknown
}

func normalizeRepositories(repositories []string) []string {
	var normalized []string
	for _, repository := range repositories {
		repository = strings.ToLower(strings.TrimSpace(repository))
		if repository != "" && !slices.Contains(normalized, repository) {
			normalized = append(normalized, repository)
		}
	}
	return normalized
}

func repositoriesNotSubscribed(requested []string, existing []domain.Subscription) []string {
	var missing []string
	for _, repository := range requested {
		subscribed := slices.ContainsFunc(existing, func(subscription domain.Subscription) bool {
			return subscription.Repository == repository
		})
		if !subscribed {
			missing = append(missing, repository)
		}
	}
	return missing
}
