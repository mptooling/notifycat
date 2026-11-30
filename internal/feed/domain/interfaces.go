package domain

import (
	"context"
	"time"

	"github.com/mptooling/notifycat/internal/kernel"
)

// SubscriptionStore persists token subscriptions.
type SubscriptionStore interface {
	List(ctx context.Context, tokenID string) ([]Subscription, error)
	// Add returns how many rows were newly inserted; already-subscribed repositories are skipped.
	Add(ctx context.Context, subscriptions NewSubscriptions) (int, error)
	// Delete returns ErrSubscriptionNotFound when the id is not the token's.
	Delete(ctx context.Context, tokenID string, id int64) (Subscription, error)
	// DeleteRepositories removes the repositories' subscriptions of every token and returns how many it removed.
	DeleteRepositories(ctx context.Context, repositories []string) (int, error)
	// Repositories returns every repository that has a subscription.
	Repositories(ctx context.Context) ([]string, error)
	// SetType returns how many subscriptions changed type; subscriptions that already have the type do not count.
	SetType(ctx context.Context, tokenID string, change TypeChange) (int, error)
}

// PullRequestStore persists open pull requests for the feed.
type PullRequestStore interface {
	Upsert(ctx context.Context, pullRequest PullRequest) error
	Delete(ctx context.Context, repository string, number int) error
	// DeleteAll removes every pull request with its deliveries and returns how many pull requests it removed.
	DeleteAll(ctx context.Context) (int, error)
	// DeleteRepositories removes the pull requests of the repositories with their deliveries and returns how many pull requests it removed.
	DeleteRepositories(ctx context.Context, repositories []string) (int, error)
	// Repositories returns every repository that has a stored pull request.
	Repositories(ctx context.Context) ([]string, error)
	// ChangedSince returns pull requests that changed at or after Since, and those delivered to the token at or after Since.
	ChangedSince(ctx context.Context, query SinceQuery) ([]PullRequest, error)
	// Find returns false when the pull request is not stored.
	Find(ctx context.Context, key PullRequestKey) (PullRequest, bool, error)
	// ReceivedSince returns pull requests the token received, solo or party, that changed or reached it at or after Since.
	ReceivedSince(ctx context.Context, query SinceQuery) ([]PullRequest, error)
	// ChangedSinceByAuthors returns pull requests of the authors that changed at or after Since, and those delivered to the token at or after Since.
	ChangedSinceByAuthors(ctx context.Context, query AuthorSinceQuery) ([]PullRequest, error)
}

// DeliveryStore records which pull requests were delivered to which token.
type DeliveryStore interface {
	// Claim returns only pull requests not yet delivered to the token, marking them delivered at most once.
	Claim(ctx context.Context, claim Claim) ([]PullRequest, error)
	// ClaimParty delivers the pull requests the turn rule lets the token take, at most once each, in one atomic step.
	ClaimParty(ctx context.Context, claim PartyClaim) (PartyClaimResult, error)
	// ClaimAuthors returns only pull requests of the authors not yet delivered to the token, marking them delivered at most once.
	ClaimAuthors(ctx context.Context, claim AuthorClaim) ([]PullRequest, error)
}

// FetchStore records when tokens fetch their pull requests.
type FetchStore interface {
	// Record stores the fetch time of the token. It keeps a stored time that is less than FetchResolution older.
	Record(ctx context.Context, tokenID string, fetchedAt time.Time) error
}

// PartySettingsResolver gives the party settings that apply to a pull request.
// It never fails. If it cannot read the changed files, it returns the
// repository's values and sets Fallback.
type PartySettingsResolver interface {
	Resolve(ctx context.Context, key PullRequestKey) PartyResolution
}

// RepositoryCatalog answers which repositories the operator configured.
type RepositoryCatalog interface {
	IsConfigured(repository string) bool
	// HasRepositories reports whether any repository, explicit or through an org tier, is configured.
	HasRepositories() bool
	// Configured returns the subset of repositories that is configured.
	Configured(repositories []string) []string
	// List returns the explicitly configured repositories and the organizations configured through an org tier.
	List() ConfiguredRepositories
}

// Clock provides the current time.
type Clock interface {
	Now() time.Time
}

// Subscriptions manages a token's repository and author subscriptions.
type Subscriptions interface {
	List(ctx context.Context, subscriber Subscriber) (SubscriptionList, error)
	// Add subscribes to the repositories with the requested type and to the authors, and returns the full list; it adds nothing when any request is rejected.
	Add(ctx context.Context, subscriber Subscriber, request SubscriptionRequest) (SubscriptionList, error)
	// ChangeType sets the type of the subscriber's repository subscriptions (nil Repositories: every one) and returns the full list.
	// It returns ErrInvalidType for an unknown type, ErrNoRepositories for a non-nil empty list and NotSubscribedError when a named repository is not subscribed; nothing changes then.
	ChangeType(ctx context.Context, subscriber Subscriber, change TypeChange) (SubscriptionList, error)
	// Remove returns ErrSubscriptionNotFound when the id is not the subscriber's.
	Remove(ctx context.Context, subscriber Subscriber, id int64) error
	// RemoveAuthor returns ErrSubscriptionNotFound when the id is not the subscriber's author subscription.
	RemoveAuthor(ctx context.Context, subscriber Subscriber, id int64) error
	// Available returns the repositories and organizations a subscriber can subscribe to.
	Available() ConfiguredRepositories
}

// PullRequests serves a token's feed of open pull requests.
type PullRequests interface {
	// Next returns pull requests not yet delivered to the subscriber and marks them delivered. It delivers party
	// repositories by the turn rule within the cap, and records the fetch.
	Next(ctx context.Context, subscriber Subscriber) ([]PullRequest, error)
	// Since returns pull requests changed after the given time without marking anything delivered.
	// On party repositories it returns only pull requests the token received.
	Since(ctx context.Context, subscriber Subscriber, since time.Time) ([]PullRequest, error)
}

// PullRequestCleaner removes stored pull requests the feed can no longer keep in sync; subscriptions and tokens stay.
type PullRequestCleaner interface {
	// RemoveAll removes every stored pull request and returns how many it removed.
	RemoveAll(ctx context.Context) (int, error)
	// RemoveUnconfigured removes the pull requests of repositories the catalog no longer configures and returns how many it removed.
	RemoveUnconfigured(ctx context.Context) (int, error)
}

// SubscriptionCleaner removes subscriptions the feed can no longer serve; tokens and stored pull requests stay.
type SubscriptionCleaner interface {
	// RemoveUnconfigured removes every token's subscriptions to repositories the catalog no longer configures and keeps the all-repositories subscription.
	// It removes nothing when the catalog configures no repository at all.
	RemoveUnconfigured(ctx context.Context) (RemovedSubscriptions, error)
}

// Recorder keeps the feed's pull-request store in sync with provider events.
type Recorder interface {
	Record(ctx context.Context, event kernel.Event) error
}

// TurnPolicy decides which waiting pull requests the fetcher may take in a party round.
type TurnPolicy interface {
	// Choose keeps the input order in Take. Taken counts pull requests at their cap; Waiting counts those
	// where another member has the turn. The caller's Loads map is not changed.
	Choose(round PartyRound) PartyDecision
}

// AuthorSource reads the people of a git host organization or workspace. It only reads and never writes to the host.
type AuthorSource interface {
	// Members returns the authors of the organization. Truncated is true when the page cap cut the list.
	// It returns an *AuthorSourceError when the host cannot be read.
	Members(ctx context.Context, organization string) (OrganizationMembers, error)
	// FindByID returns the author with the host's account ID, or false when the host does not know it.
	FindByID(ctx context.Context, id string) (Author, bool, error)
	// FindByNickname returns the author with the nickname or login, or false when the host does not know it or has no such lookup.
	FindByNickname(ctx context.Context, nickname string) (Author, bool, error)
	// FindByEmail returns the members of the organization with the email. It refuses an email that could change the host query.
	FindByEmail(ctx context.Context, organization, email string) ([]Author, error)
	// IDForm says how the host treats the value as an author ID. It never calls the host.
	IDForm(value string) AuthorIDForm
}

// AuthorDirectory finds the people who can author pull requests in the configured organizations.
type AuthorDirectory interface {
	// List returns the authors whose nickname or name contains the query, sorted by nickname; an empty query returns all of them.
	// It refreshes the organizations in parallel under the request timeout of the directory. It starts at most
	// AuthorDirectoryParallelReads refreshes at a time, and waiting for a refresh already in flight takes no slot.
	// When the context or the timeout ends, an organization whose refresh did not finish gives its old list,
	// or counts as failed when it has none. It returns ErrAuthorDirectoryUnavailable only when no organization has a list.
	List(ctx context.Context, query string) ([]Author, error)
	// Resolve finds the authors one typed value can mean: a stable ID, a nickname, a display name, or an email.
	// It returns ErrAuthorDirectoryUnavailable when the git host cannot answer. It is ResolveAll with one value.
	Resolve(ctx context.Context, value string) (AuthorLookup, error)
	// ResolveAll resolves the typed values of one request and returns one lookup for each value, in order.
	// After the first host failure in the call, it makes no more host calls: a stable ID is then kept without a check,
	// and any other value that needs the host gives ErrAuthorDirectoryUnavailable. A forbidden email filter is an answer, not a failure.
	// It returns ErrAuthorDirectoryUnavailable when the context or the request timeout of the directory ends before every value is resolved,
	// and never keeps a stable ID unchecked then.
	ResolveAll(ctx context.Context, values []string) ([]AuthorLookup, error)
	// Cached returns the authors of the IDs that the directory holds in memory, keyed by ID. It never calls the git host.
	Cached(ids []string) map[string]Author
}

// AuthorSubscriptionStore persists the authors that tokens follow.
type AuthorSubscriptionStore interface {
	List(ctx context.Context, tokenID string) ([]AuthorSubscription, error)
	// Add returns how many rows were newly inserted; authors already followed are skipped.
	Add(ctx context.Context, subscriptions NewAuthorSubscriptions) (int, error)
	// Delete returns ErrSubscriptionNotFound when the id is not the token's.
	Delete(ctx context.Context, tokenID string, id int64) (AuthorSubscription, error)
}

// TargetFeed selects pull requests for a token by one subscription target other than repository.
type TargetFeed interface {
	Target() SubscriptionTarget
	// Claim delivers the matching pull requests not yet delivered to the token, at most once each, except those of the excluded repositories.
	Claim(ctx context.Context, claim TargetClaim) ([]PullRequest, error)
	// Since returns matching pull requests changed, or delivered to the token, at or after the time, except those of the excluded repositories.
	Since(ctx context.Context, query TargetSinceQuery) ([]PullRequest, error)
}
