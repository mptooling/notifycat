// Package store owns the database schema, GORM models, repositories, and the
// goose-driven migration runner. Callers depend on small interfaces declared
// where they consume the store (handler packages); only this package needs to
// know about GORM.
package persistence

import (
	"time"

	routingdomain "github.com/mptooling/notifycat/internal/routing/domain"
)

// ErrNotFound aliases the routing domain sentinel so all existing callers keep the same value.
var ErrNotFound = routingdomain.ErrNotFound

// Reactions aliases the routing domain value object during the migration.
type Reactions = routingdomain.Reactions

// PullRequest is one tracked PR. (Repository, PRNumber) is the natural key;
// CreatedAt is kept for later statistics, UpdatedAt is the activity clock
// (bumped on open and every review/comment) driving digest idle-detection and
// cleanup, and ClosedAt (nil = open) marks merged/closed so the digest skips it.
type PullRequest struct {
	ID         uint       `gorm:"primaryKey"`
	Repository string     `gorm:"column:gh_repository;not null"`
	PRNumber   int        `gorm:"column:pr_number;not null"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
	UpdatedAt  time.Time  `gorm:"column:updated_at;not null"`
	ClosedAt   *time.Time `gorm:"column:closed_at"`
	Messages   []Message  `gorm:"foreignKey:PullRequestID;constraint:OnDelete:CASCADE"`
}

// TableName pins the table name; do not rely on GORM pluralization.
func (PullRequest) TableName() string { return "pull_requests" }

// Message is one posted messenger message for a PR. (PullRequestID, Channel) is
// unique — at most one message per channel per PR. Channel is a room in the
// messenger; MessageID is the messenger's id for the post (Slack's ts).
type Message struct {
	ID            uint   `gorm:"primaryKey"`
	PullRequestID uint   `gorm:"column:pull_request_id;not null"`
	Channel       string `gorm:"column:channel;not null"`
	MessageID     string `gorm:"column:message_id;not null"`
}

// TableName pins the table name.
func (Message) TableName() string { return "messages" }

// CodeReview is one review "session" for a PR: who started reviewing it and
// when, with FinishedAt nil while the review is in progress and set once the
// reviewer's GitHub review lands. It hangs off a PullRequest (cascade-deleted
// with it) and a partial unique index enforces at most one active (FinishedAt
// IS NULL) review per PR — finished rows accumulate as history.
type CodeReview struct {
	ID            uint       `gorm:"primaryKey"`
	PullRequestID uint       `gorm:"column:pull_request_id;not null"`
	SlackUserID   string     `gorm:"column:slack_user_id;not null"`
	SlackUserName string     `gorm:"column:slack_user_name"`
	StartedAt     time.Time  `gorm:"column:started_at;not null"`
	FinishedAt    *time.Time `gorm:"column:finished_at"`
}

// TableName pins the table name.
func (CodeReview) TableName() string { return "code_reviews" }

// ScheduledNotification is one queued PR announcement for one channel under the
// scheduled notification strategy. SentAt nil means it waits for the next tick.
// (PullRequestID, Channel) is unique, so a PR is announced in a channel once; it
// is cascade-deleted with its PullRequest.
type ScheduledNotification struct {
	ID            uint       `gorm:"primaryKey"`
	PullRequestID uint       `gorm:"column:pull_request_id;not null"`
	Channel       string     `gorm:"column:channel;not null"`
	Mentions      []string   `gorm:"column:mentions;serializer:json;not null"`
	Title         string     `gorm:"column:title;not null"`
	URL           string     `gorm:"column:url;not null"`
	Author        string     `gorm:"column:author;not null"`
	QueuedAt      time.Time  `gorm:"column:queued_at;not null"`
	SentAt        *time.Time `gorm:"column:sent_at"`
}

// TableName pins the table name.
func (ScheduledNotification) TableName() string { return "scheduled_notifications" }

// Target aliases the routing domain value object during the migration.
type Target = routingdomain.Target

// RepoMapping aliases the routing domain value object during the migration.
type RepoMapping = routingdomain.RepoMapping

// AccessInvite is a one-time invite; UsedAt is set when it is redeemed.
type AccessInvite struct {
	ID         string     `gorm:"primaryKey"`
	User       string     `gorm:"column:user;not null"`
	SecretHash string     `gorm:"column:secret_hash;not null"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null"`
	UsedAt     *time.Time `gorm:"column:used_at"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
}

// TableName pins the table name.
func (AccessInvite) TableName() string { return "access_invites" }

// AccessToken is a long-lived agent token stored as a hash.
type AccessToken struct {
	ID         string     `gorm:"primaryKey"`
	User       string     `gorm:"column:user;not null"`
	SecretHash string     `gorm:"column:secret_hash;not null"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null"`
	LastUsedAt *time.Time `gorm:"column:last_used_at"`
}

// TableName pins the table name.
func (AccessToken) TableName() string { return "access_tokens" }

// FeedSubscription is one repository (or "*") an agent token follows.
type FeedSubscription struct {
	ID         int64     `gorm:"primaryKey;autoIncrement"`
	TokenID    string    `gorm:"column:token_id;not null"`
	Repository string    `gorm:"column:repository;not null"`
	Type       string    `gorm:"column:type;not null;default:solo"`
	CreatedAt  time.Time `gorm:"column:created_at;not null;autoCreateTime:false"`
}

// TableName pins the table name.
func (FeedSubscription) TableName() string { return "feed_subscriptions" }

// FeedPullRequest is the latest known state of an open pull request.
type FeedPullRequest struct {
	Repository   string     `gorm:"column:repository;primaryKey"`
	Number       int        `gorm:"column:number;primaryKey"`
	Title        string     `gorm:"column:title"`
	Description  string     `gorm:"column:description"`
	URL          string     `gorm:"column:url"`
	AuthorID     string     `gorm:"column:author_id"`
	SourceBranch string     `gorm:"column:source_branch"`
	TargetBranch string     `gorm:"column:target_branch"`
	HeadSHA      string     `gorm:"column:head_sha;not null"`
	CreatedAt    *time.Time `gorm:"column:created_at;autoCreateTime:false"`
	UpdatedAt    time.Time  `gorm:"column:updated_at;not null;autoUpdateTime:false"`

	PartyReviewers  int        `gorm:"column:party_reviewers;not null;default:1"`
	RecordedAt      *time.Time `gorm:"column:recorded_at;autoCreateTime:false"`
	PartyDeadlineAt *time.Time `gorm:"column:party_deadline_at;autoCreateTime:false"`
	KeepStoredParty bool       `gorm:"-"`
}

// TableName pins the table name.
func (FeedPullRequest) TableName() string { return "feed_pull_requests" }

// FeedDelivery records that a token already received a pull request.
type FeedDelivery struct {
	TokenID     string    `gorm:"column:token_id;primaryKey"`
	Repository  string    `gorm:"column:repository;primaryKey"`
	Number      int       `gorm:"column:number;primaryKey"`
	DeliveredAt time.Time `gorm:"column:delivered_at;not null;autoCreateTime:false"`
	Party       bool      `gorm:"column:party;not null;default:false"`
}

// TableName pins the table name.
func (FeedDelivery) TableName() string { return "feed_deliveries" }

// FeedSubscriptionBatch is a set of repositories to subscribe a token to.
type FeedSubscriptionBatch struct {
	TokenID      string
	Repositories []string
	CreatedAt    time.Time
	Type         string
}

// FeedTypeChange sets the type of a token's subscriptions; nil Repositories means every subscription.
type FeedTypeChange struct {
	TokenID      string
	Repositories []string
	Type         string
}

// FeedFetch is the last time a token fetched its pull requests.
type FeedFetch struct {
	TokenID   string    `gorm:"column:token_id;primaryKey"`
	FetchedAt time.Time `gorm:"column:fetched_at;not null"`
}

// TableName pins the table name.
func (FeedFetch) TableName() string { return "feed_fetches" }

// FeedFetchRecord is a fetch time to store. A stored fetch time at or after ReplaceBefore stays.
type FeedFetchRecord struct {
	TokenID       string
	FetchedAt     time.Time
	ReplaceBefore time.Time
}

// FeedPartyLoad counts the party deliveries of a token for a repository on a day.
type FeedPartyLoad struct {
	TokenID    string `gorm:"column:token_id;primaryKey"`
	Repository string `gorm:"column:repository;primaryKey"`
	Day        string `gorm:"column:day;primaryKey"`
	Taken      int    `gorm:"column:taken;not null"`
}

// TableName pins the table name.
func (FeedPartyLoad) TableName() string { return "feed_party_loads" }

// FeedSinceQuery asks for the pull requests of the repositories that changed, or reached the token, at or after Since.
type FeedSinceQuery struct {
	TokenID      string
	Repositories []string
	Since        time.Time
}

// FeedClaim asks for the pull requests a token has not received yet.
type FeedClaim struct {
	TokenID      string
	Repositories []string
	DeliveredAt  time.Time
}

// FeedPullRequestKey names one feed pull request.
type FeedPullRequestKey struct {
	Repository string `json:"repository"`
	Number     int    `json:"number"`
}

// FeedWaitingPullRequest holds the columns of a waiting pull request that the turn rule reads.
type FeedWaitingPullRequest struct {
	Repository      string
	Number          int
	UpdatedAt       time.Time
	PartyReviewers  int
	PartyDeadlineAt *time.Time
}

// FeedPartySnapshot is what a party claim reads before Choose: the pull requests the token did not
// receive that are below their cap, in feed order, every delivery of them, and the other active party
// members and the loads of the day for their repositories.
type FeedPartySnapshot struct {
	Waiting    []FeedWaitingPullRequest
	Deliveries []FeedDelivery
	Members    map[string][]string
	Loads      []FeedPartyLoad
}

// FeedPartyClaimResult is what a party claim delivered, and how many pull requests the token did not
// receive are already at their cap.
type FeedPartyClaimResult struct {
	Claimed []FeedPullRequest
	Taken   int
}

// FeedPartyClaim asks for the party pull requests that Choose picks for a token.
type FeedPartyClaim struct {
	TokenID      string
	Repositories []string
	DeliveredAt  time.Time
	Day          string
	ActiveSince  time.Time
	Choose       func(FeedPartySnapshot) []FeedPullRequestKey
}

// FeedAuthorSubscription is one pull request author an agent token follows.
type FeedAuthorSubscription struct {
	ID        int64     `gorm:"primaryKey;autoIncrement"`
	TokenID   string    `gorm:"column:token_id;not null"`
	AuthorID  string    `gorm:"column:author_id;not null"`
	CreatedAt time.Time `gorm:"column:created_at;not null;autoCreateTime:false"`
}

// TableName pins the table name.
func (FeedAuthorSubscription) TableName() string { return "feed_author_subscriptions" }

// FeedAuthorSubscriptionBatch is a set of authors to subscribe a token to.
type FeedAuthorSubscriptionBatch struct {
	TokenID   string
	AuthorIDs []string
	CreatedAt time.Time
}

// FeedAuthorClaim asks for the pull requests of the authors in the repositories that a token has not received yet.
type FeedAuthorClaim struct {
	TokenID      string
	AuthorIDs    []string
	Repositories []string
	DeliveredAt  time.Time
}

// FeedAuthorSinceQuery asks for the pull requests of the authors in the repositories that changed, or reached the token, at or after Since.
type FeedAuthorSinceQuery struct {
	TokenID      string
	AuthorIDs    []string
	Repositories []string
	Since        time.Time
}
