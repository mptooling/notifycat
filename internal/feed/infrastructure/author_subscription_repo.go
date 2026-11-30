package infrastructure

import (
	"context"
	"errors"
	"fmt"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/platform/persistence"
)

// AuthorSubscriptionRepo adapts persistence.FeedAuthorSubscriptions to domain.AuthorSubscriptionStore.
type AuthorSubscriptionRepo struct {
	subscriptions *persistence.FeedAuthorSubscriptions
}

var _ domain.AuthorSubscriptionStore = (*AuthorSubscriptionRepo)(nil)

// NewAuthorSubscriptionRepo wraps the author subscriptions repository.
func NewAuthorSubscriptionRepo(subscriptions *persistence.FeedAuthorSubscriptions) *AuthorSubscriptionRepo {
	return &AuthorSubscriptionRepo{subscriptions: subscriptions}
}

// List implements domain.AuthorSubscriptionStore.
func (repo *AuthorSubscriptionRepo) List(ctx context.Context, tokenID string) ([]domain.AuthorSubscription, error) {
	rows, err := repo.subscriptions.List(ctx, tokenID)
	if err != nil {
		return nil, fmt.Errorf("feed: list author subscriptions: %w", err)
	}
	subscriptions := make([]domain.AuthorSubscription, 0, len(rows))
	for _, row := range rows {
		subscriptions = append(subscriptions, authorSubscriptionFromRow(row))
	}
	return subscriptions, nil
}

// Add implements domain.AuthorSubscriptionStore.
func (repo *AuthorSubscriptionRepo) Add(ctx context.Context, newSubscriptions domain.NewAuthorSubscriptions) (int, error) {
	added, err := repo.subscriptions.Add(ctx, persistence.FeedAuthorSubscriptionBatch{
		TokenID:   newSubscriptions.TokenID,
		AuthorIDs: newSubscriptions.AuthorIDs,
		CreatedAt: newSubscriptions.CreatedAt,
	})
	if err != nil {
		return 0, fmt.Errorf("feed: add author subscriptions: %w", err)
	}
	return added, nil
}

// Delete implements domain.AuthorSubscriptionStore.
func (repo *AuthorSubscriptionRepo) Delete(ctx context.Context, tokenID string, id int64) (domain.AuthorSubscription, error) {
	row, err := repo.subscriptions.Delete(ctx, tokenID, id)
	if errors.Is(err, persistence.ErrNotFound) {
		return domain.AuthorSubscription{}, domain.ErrSubscriptionNotFound
	}
	if err != nil {
		return domain.AuthorSubscription{}, fmt.Errorf("feed: delete author subscription: %w", err)
	}
	return authorSubscriptionFromRow(row), nil
}

func authorSubscriptionFromRow(row persistence.FeedAuthorSubscription) domain.AuthorSubscription {
	return domain.AuthorSubscription{
		ID:        row.ID,
		TokenID:   row.TokenID,
		AuthorID:  row.AuthorID,
		CreatedAt: row.CreatedAt,
	}
}
