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
	store       domain.SubscriptionStore
	authorStore domain.AuthorSubscriptionStore
	authors     domain.AuthorDirectory
	catalog     domain.RepositoryCatalog
	clock       domain.Clock
	logger      *slog.Logger
}

var _ domain.Subscriptions = (*Subscriptions)(nil)

// NewSubscriptions builds Subscriptions.
func NewSubscriptions(params domain.SubscriptionsParams) *Subscriptions {
	return &Subscriptions{
		store:       params.Subscriptions,
		authorStore: params.AuthorSubscriptions,
		authors:     params.Authors,
		catalog:     params.Catalog,
		clock:       params.Clock,
		logger:      params.Logger,
	}
}

// List implements domain.Subscriptions.
func (subscriptions *Subscriptions) List(ctx context.Context, subscriber domain.Subscriber) (domain.SubscriptionList, error) {
	listed, err := subscriptions.store.List(ctx, subscriber.TokenID)
	if err != nil {
		return domain.SubscriptionList{}, fmt.Errorf("list subscriptions: %w", err)
	}
	listedAuthors, err := subscriptions.authorStore.List(ctx, subscriber.TokenID)
	if err != nil {
		return domain.SubscriptionList{}, fmt.Errorf("list author subscriptions: %w", err)
	}
	if listedAuthors == nil {
		listedAuthors = []domain.AuthorSubscription{}
	}
	return domain.SubscriptionList{Repositories: listed, Authors: listedAuthors}, nil
}

// Add implements domain.Subscriptions.
func (subscriptions *Subscriptions) Add(ctx context.Context, subscriber domain.Subscriber, request domain.SubscriptionRequest) (domain.SubscriptionList, error) {
	plan, err := subscriptions.planAdd(ctx, subscriber, request)
	if err != nil {
		return domain.SubscriptionList{}, err
	}
	if err := subscriptions.addRepositories(ctx, subscriber, plan.repositories, plan.subscriptionType); err != nil {
		return domain.SubscriptionList{}, err
	}
	if err := subscriptions.addAuthors(ctx, subscriber, plan.authorIDs); err != nil {
		return domain.SubscriptionList{}, err
	}
	subscriptions.logNotVerified(ctx, subscriber, plan.notVerifiedIDs)
	return subscriptions.List(ctx, subscriber)
}

type addPlan struct {
	subscriptionType domain.SubscriptionType
	repositories     []string
	authorIDs        []string
	notVerifiedIDs   []string
}

func (subscriptions *Subscriptions) planAdd(ctx context.Context, subscriber domain.Subscriber, request domain.SubscriptionRequest) (addPlan, error) {
	subscriptionType, err := requestedType(request)
	if err != nil {
		return addPlan{}, err
	}
	requestedRepositories := normalizeRepositories(request.Repositories)
	typedAuthors := normalizeAuthors(request.Authors)
	if len(requestedRepositories) == 0 && len(typedAuthors) == 0 {
		return addPlan{}, domain.ErrNoRepositories
	}
	if len(typedAuthors) > domain.MaxAuthorsPerRequest {
		return addPlan{}, domain.ErrTooManyAuthorSubscriptions
	}
	if unknown := subscriptions.unknownRepositories(requestedRepositories); len(unknown) > 0 {
		return addPlan{}, &domain.UnknownRepositoriesError{Repositories: unknown}
	}
	resolved, err := subscriptions.resolveAuthors(ctx, typedAuthors)
	if err != nil {
		return addPlan{}, err
	}
	newRepositories, err := subscriptions.repositoriesToAdd(ctx, subscriber, requestedRepositories)
	if err != nil {
		return addPlan{}, err
	}
	newAuthorIDs, err := subscriptions.authorsToAdd(ctx, subscriber, resolved.authorIDs)
	if err != nil {
		return addPlan{}, err
	}
	return addPlan{
		subscriptionType: subscriptionType,
		repositories:     newRepositories,
		authorIDs:        newAuthorIDs,
		notVerifiedIDs:   onlyIn(resolved.notVerifiedIDs, newAuthorIDs),
	}, nil
}

func onlyIn(authorIDs, kept []string) []string {
	return slices.DeleteFunc(slices.Clone(authorIDs), func(authorID string) bool { return !slices.Contains(kept, authorID) })
}

func requestedType(request domain.SubscriptionRequest) (domain.SubscriptionType, error) {
	subscriptionType := request.Type
	if subscriptionType == "" {
		subscriptionType = domain.SubscriptionTypeSolo
	}
	if !subscriptionType.Valid() {
		return "", domain.ErrInvalidType
	}
	return subscriptionType, nil
}

type resolvedAuthors struct {
	authorIDs      []string
	notVerifiedIDs []string
}

func (subscriptions *Subscriptions) logNotVerified(ctx context.Context, subscriber domain.Subscriber, authorIDs []string) {
	if len(authorIDs) == 0 {
		return
	}
	subscriptions.logger.InfoContext(ctx, "feed author not verified", "user", subscriber.User, "token_id", subscriber.TokenID, "author_ids", authorIDs)
}

func (subscriptions *Subscriptions) resolveAuthors(ctx context.Context, typedAuthors []string) (resolvedAuthors, error) {
	var resolved resolvedAuthors
	if len(typedAuthors) == 0 {
		return resolved, nil
	}
	lookups, err := subscriptions.authors.ResolveAll(ctx, typedAuthors)
	if errors.Is(err, domain.ErrAuthorDirectoryUnavailable) {
		return resolvedAuthors{}, err
	}
	if err != nil {
		return resolvedAuthors{}, fmt.Errorf("resolve author: %w", err)
	}
	var unknown []string
	var ambiguous []domain.AuthorMatch
	for index, lookup := range lookups {
		typed := typedAuthors[index]
		switch len(lookup.Matches) {
		case 0:
			unknown = append(unknown, typed)
		case 1:
			resolved.add(lookup)
		default:
			ambiguous = append(ambiguous, domain.AuthorMatch{Query: typed, Candidates: lookup.Matches})
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return resolvedAuthors{}, &domain.UnknownAuthorsError{Authors: unknown}
	}
	if len(ambiguous) > 0 {
		return resolvedAuthors{}, &domain.AmbiguousAuthorsError{Matches: ambiguous}
	}
	return resolved, nil
}

func (resolved *resolvedAuthors) add(lookup domain.AuthorLookup) {
	authorID := lookup.Matches[0].ID
	if slices.Contains(resolved.authorIDs, authorID) {
		return
	}
	resolved.authorIDs = append(resolved.authorIDs, authorID)
	if !lookup.Verified {
		resolved.notVerifiedIDs = append(resolved.notVerifiedIDs, authorID)
	}
}

func (subscriptions *Subscriptions) repositoriesToAdd(ctx context.Context, subscriber domain.Subscriber, requested []string) ([]string, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	existing, err := subscriptions.store.List(ctx, subscriber.TokenID)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	newRepositories := repositoriesNotSubscribed(requested, existing)
	if len(existing)+len(newRepositories) > domain.MaxSubscriptionsPerToken {
		return nil, domain.ErrTooManySubscriptions
	}
	return newRepositories, nil
}

func (subscriptions *Subscriptions) authorsToAdd(ctx context.Context, subscriber domain.Subscriber, requestedAuthorIDs []string) ([]string, error) {
	if len(requestedAuthorIDs) == 0 {
		return nil, nil
	}
	existing, err := subscriptions.authorStore.List(ctx, subscriber.TokenID)
	if err != nil {
		return nil, fmt.Errorf("list author subscriptions: %w", err)
	}
	var newAuthorIDs []string
	for _, authorID := range requestedAuthorIDs {
		followed := slices.ContainsFunc(existing, func(subscription domain.AuthorSubscription) bool {
			return subscription.AuthorID == authorID
		})
		if !followed {
			newAuthorIDs = append(newAuthorIDs, authorID)
		}
	}
	if len(existing)+len(newAuthorIDs) > domain.MaxAuthorSubscriptionsPerToken {
		return nil, domain.ErrTooManyAuthorSubscriptions
	}
	return newAuthorIDs, nil
}

func (subscriptions *Subscriptions) addRepositories(ctx context.Context, subscriber domain.Subscriber, repositories []string, subscriptionType domain.SubscriptionType) error {
	if len(repositories) == 0 {
		return nil
	}
	added, err := subscriptions.store.Add(ctx, domain.NewSubscriptions{
		TokenID:      subscriber.TokenID,
		Repositories: repositories,
		Type:         subscriptionType,
		CreatedAt:    subscriptions.clock.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("add subscriptions: %w", err)
	}
	if added > 0 {
		subscriptions.logger.InfoContext(ctx, "feed subscriptions added", "user", subscriber.User, "token_id", subscriber.TokenID, "count", added)
	}
	return nil
}

func (subscriptions *Subscriptions) addAuthors(ctx context.Context, subscriber domain.Subscriber, authorIDs []string) error {
	if len(authorIDs) == 0 {
		return nil
	}
	added, err := subscriptions.authorStore.Add(ctx, domain.NewAuthorSubscriptions{
		TokenID:   subscriber.TokenID,
		AuthorIDs: authorIDs,
		CreatedAt: subscriptions.clock.Now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("add author subscriptions: %w", err)
	}
	if added > 0 {
		subscriptions.logger.InfoContext(ctx, "feed author subscriptions added", "user", subscriber.User, "token_id", subscriber.TokenID, "count", added)
	}
	return nil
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
func (subscriptions *Subscriptions) RemoveAuthor(ctx context.Context, subscriber domain.Subscriber, id int64) error {
	removed, err := subscriptions.authorStore.Delete(ctx, subscriber.TokenID, id)
	if err != nil {
		return fmt.Errorf("delete author subscription: %w", err)
	}
	subscriptions.logger.InfoContext(ctx, "feed author subscription removed", "user", subscriber.User, "token_id", subscriber.TokenID, "author_id", removed.AuthorID)
	return nil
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

func normalizeAuthors(authors []string) []string {
	var normalized []string
	for _, author := range authors {
		author = strings.TrimSpace(author)
		seen := slices.ContainsFunc(normalized, func(kept string) bool { return strings.EqualFold(kept, author) })
		if author != "" && !seen {
			normalized = append(normalized, author)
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
