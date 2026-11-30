package persistence

import (
	"context"
	"encoding/json"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FeedAuthorSubscriptions persists which pull request authors each token follows.
type FeedAuthorSubscriptions struct {
	db *gorm.DB
}

// NewFeedAuthorSubscriptions constructs a FeedAuthorSubscriptions repository bound to db.
func NewFeedAuthorSubscriptions(db *gorm.DB) *FeedAuthorSubscriptions {
	return &FeedAuthorSubscriptions{db: db}
}

// List returns the token's author subscriptions in id order.
func (r *FeedAuthorSubscriptions) List(ctx context.Context, tokenID string) ([]FeedAuthorSubscription, error) {
	var subscriptions []FeedAuthorSubscription
	err := r.db.WithContext(ctx).Where("token_id = ?", tokenID).Order("id").Find(&subscriptions).Error
	if err != nil {
		return nil, fmt.Errorf("store: list feed author subscriptions: %w", err)
	}
	return subscriptions, nil
}

// Add inserts the authors not yet subscribed and returns how many were new.
func (r *FeedAuthorSubscriptions) Add(ctx context.Context, batch FeedAuthorSubscriptionBatch) (int, error) {
	if len(batch.AuthorIDs) == 0 {
		return 0, nil
	}
	createdAt := batch.CreatedAt.UTC()
	rows := make([]FeedAuthorSubscription, 0, len(batch.AuthorIDs))
	for _, authorID := range batch.AuthorIDs {
		rows = append(rows, FeedAuthorSubscription{TokenID: batch.TokenID, AuthorID: authorID, CreatedAt: createdAt})
	}
	result := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "token_id"}, {Name: "author_id"}},
			DoNothing: true,
		}).
		Create(&rows)
	if result.Error != nil {
		return 0, fmt.Errorf("store: add feed author subscriptions: %w", result.Error)
	}
	return int(result.RowsAffected), nil
}

// Delete removes the token's author subscription and returns it, or ErrNotFound.
func (r *FeedAuthorSubscriptions) Delete(ctx context.Context, tokenID string, id int64) (FeedAuthorSubscription, error) {
	var deleted []FeedAuthorSubscription
	err := r.db.WithContext(ctx).Raw(
		"DELETE FROM feed_author_subscriptions WHERE id = ? AND token_id = ? RETURNING id, token_id, author_id, created_at",
		id, tokenID,
	).Scan(&deleted).Error
	if err != nil {
		return FeedAuthorSubscription{}, fmt.Errorf("store: delete feed author subscription: %w", err)
	}
	if len(deleted) == 0 {
		return FeedAuthorSubscription{}, ErrNotFound
	}
	return deleted[0], nil
}

// ClaimAuthors writes first so SQLite never upgrades a read lock, which fails at once with SQLITE_BUSY.
func (r *FeedDeliveries) ClaimAuthors(ctx context.Context, claim FeedAuthorClaim) ([]FeedPullRequest, error) {
	if len(claim.AuthorIDs) == 0 || len(claim.Repositories) == 0 {
		return []FeedPullRequest{}, nil
	}
	authorIDs, repositories, encodeErr := authorFilterJSON(claim.AuthorIDs, claim.Repositories)
	if encodeErr != nil {
		return nil, fmt.Errorf("store: claim feed author pull requests: %w", encodeErr)
	}
	claimed := []FeedPullRequest{}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var inserted []FeedPullRequestKey
		insertErr := tx.Raw(
			`INSERT INTO feed_deliveries (token_id, repository, number, delivered_at)
			 SELECT ?, repository, number, ? FROM feed_pull_requests
			 WHERE author_id IN (SELECT value FROM json_each(?))
			   AND repository IN (SELECT value FROM json_each(?))
			 ON CONFLICT DO NOTHING RETURNING repository, number`,
			claim.TokenID, claim.DeliveredAt.UTC(), authorIDs, repositories,
		).Scan(&inserted).Error
		if insertErr != nil {
			return fmt.Errorf("insert author deliveries: %w", insertErr)
		}
		if len(inserted) == 0 {
			return nil
		}
		insertedKeys, keysErr := keysJSON(inserted)
		if keysErr != nil {
			return keysErr
		}
		readErr := tx.Where("(repository, number) IN "+keysFromJSONSQL, insertedKeys).
			Order("updated_at, repository, number").
			Find(&claimed).Error
		if readErr != nil {
			return fmt.Errorf("read claimed author pull requests: %w", readErr)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: claim feed author pull requests: %w", err)
	}
	return claimed, nil
}

// ChangedSinceByAuthors returns pull requests of the authors in the repositories updated at or after since,
// or delivered to the token at or after since.
func (r *FeedPullRequests) ChangedSinceByAuthors(ctx context.Context, query FeedAuthorSinceQuery) ([]FeedPullRequest, error) {
	if len(query.AuthorIDs) == 0 || len(query.Repositories) == 0 {
		return []FeedPullRequest{}, nil
	}
	authorIDs, repositories, encodeErr := authorFilterJSON(query.AuthorIDs, query.Repositories)
	if encodeErr != nil {
		return nil, fmt.Errorf("store: feed author pull requests changed since: %w", encodeErr)
	}
	since := query.Since.UTC()
	pullRequests := []FeedPullRequest{}
	err := r.db.WithContext(ctx).
		Where(`author_id IN (SELECT value FROM json_each(?))
			AND repository IN (SELECT value FROM json_each(?))
			AND (updated_at >= ? OR EXISTS (
			SELECT 1 FROM feed_deliveries own_delivery WHERE own_delivery.token_id = ?
			AND own_delivery.repository = feed_pull_requests.repository
			AND own_delivery.number = feed_pull_requests.number
			AND own_delivery.delivered_at >= ?))`, authorIDs, repositories, since, query.TokenID, since).
		Order("updated_at, repository, number").
		Find(&pullRequests).Error
	if err != nil {
		return nil, fmt.Errorf("store: feed author pull requests changed since: %w", err)
	}
	return pullRequests, nil
}

func authorFilterJSON(authorIDs []string, repositories []string) (string, string, error) {
	encodedAuthorIDs, authorErr := json.Marshal(authorIDs)
	if authorErr != nil {
		return "", "", fmt.Errorf("encode author ids: %w", authorErr)
	}
	encodedRepositories, repositoryErr := json.Marshal(repositories)
	if repositoryErr != nil {
		return "", "", fmt.Errorf("encode repositories: %w", repositoryErr)
	}
	return string(encodedAuthorIDs), string(encodedRepositories), nil
}
