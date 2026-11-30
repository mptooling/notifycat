package domain

import (
	"log/slog"
	"time"
)

// Subscriber identifies the agent token making a request.
type Subscriber struct {
	TokenID string
	User    string
}

// Subscription is one repository a token follows.
type Subscription struct {
	ID         int64
	TokenID    string
	Repository string
	Type       SubscriptionType
	CreatedAt  time.Time
}

// PullRequest is the feed's view of an open pull request; it carries no author name.
type PullRequest struct {
	Repository   string
	Number       int
	Title        string
	Description  string
	URL          string
	AuthorID     string
	SourceBranch string
	TargetBranch string
	HeadSHA      string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	Party        PartyState
	// KeepStoredParty tells the store not to overwrite the party columns of a row that has a record time.
	KeepStoredParty bool
}

// ConfiguredRepositories is what a token can subscribe to.
type ConfiguredRepositories struct {
	// Repositories are the explicitly configured repositories, sorted.
	Repositories []string
	// Organizations have an org tier, so each of their repositories is configured too; sorted.
	Organizations []string
}

// SubscriptionRequest asks to subscribe to repositories and authors; an empty Type means solo and applies to repositories only.
type SubscriptionRequest struct {
	Repositories []string
	Authors      []string
	Type         SubscriptionType
}

// NewSubscriptions asks the store to subscribe a token to repositories.
type NewSubscriptions struct {
	TokenID      string
	Repositories []string
	Type         SubscriptionType
	CreatedAt    time.Time
}

// Claim asks the store to mark pull requests delivered to a token and return the newly claimed ones.
type Claim struct {
	TokenID      string
	Repositories []string
	DeliveredAt  time.Time
}

// SubscriptionsParams are the dependencies of the subscriptions use case.
type SubscriptionsParams struct {
	Subscriptions       SubscriptionStore
	AuthorSubscriptions AuthorSubscriptionStore
	Authors             AuthorDirectory
	Catalog             RepositoryCatalog
	Clock               Clock
	Logger              *slog.Logger
}

// PullRequestsParams are the dependencies of the pull-requests use case.
type PullRequestsParams struct {
	Subscriptions SubscriptionStore
	Targets       []TargetFeed
	PullRequests  PullRequestStore
	Deliveries    DeliveryStore
	Fetches       FetchStore
	Catalog       RepositoryCatalog
	Clock         Clock
	Logger        *slog.Logger
}

// RecorderParams are the dependencies of the recorder.
type RecorderParams struct {
	PullRequests  PullRequestStore
	Catalog       RepositoryCatalog
	Clock         Clock
	PartySettings PartySettingsResolver
}

// RemovedSubscriptions reports what a subscription cleanup removed.
type RemovedSubscriptions struct {
	// Count is the number of removed subscription rows, across all tokens.
	Count int
	// Repositories are the repositories whose subscriptions were removed, sorted.
	Repositories []string
}

// PullRequestKey names one pull request.
type PullRequestKey struct {
	Repository string
	Number     int
}

// PartyState is the party record of a pull request. A zero DeadlineAt means the timer ran out.
type PartyState struct {
	Reviewers  int
	RecordedAt time.Time
	DeadlineAt time.Time
}

// PartyMember is one token inside one repository.
type PartyMember struct {
	TokenID    string
	Repository string
}

// WaitingPullRequest is a pull request a party fetcher could take.
type WaitingPullRequest struct {
	Key             PullRequestKey
	Party           PartyState
	PartyDeliveries int
	// Candidates are the other members of the repository, not away, without a delivery of this pull request.
	Candidates []string
}

// PartyRound is the input of one party claim.
type PartyRound struct {
	TokenID      string
	Now          time.Time
	PullRequests []WaitingPullRequest
	Loads        map[PartyMember]int
}

// PartyDecision is the outcome of one party claim.
type PartyDecision struct {
	Take    []PullRequestKey
	Taken   int
	Waiting int
}

// PartySettings are the global review party settings.
type PartySettings struct {
	Reviewers int
	Deadline  time.Duration
}

// PartyResolution is the outcome of resolving the party settings of one pull request.
type PartyResolution struct {
	Settings PartySettings
	// Fallback is true when the changed files could not be read and Settings holds the repository's values.
	Fallback bool
}

// TypeChange sets the type of a token's subscriptions; nil Repositories means every subscription.
type TypeChange struct {
	Repositories []string
	Type         SubscriptionType
}

// SinceQuery asks for the pull requests of the repositories that changed, or reached the token, at or after Since.
type SinceQuery struct {
	TokenID      string
	Repositories []string
	Since        time.Time
}

// PartyClaim asks the store to deliver party pull requests to a token.
type PartyClaim struct {
	TokenID      string
	Repositories []string
	DeliveredAt  time.Time
	Day          string
	ActiveSince  time.Time
}

// LoadDay returns the UTC date of the moment, so the party loads start again at 00:00 UTC.
func LoadDay(moment time.Time) string {
	return moment.UTC().Format(DayLayout)
}

// PartyClaimResult is what a party claim delivered and how the turn rule judged the rest.
type PartyClaimResult struct {
	Delivered []PullRequest
	Taken     int
	Waiting   int
}

// Author is one person who can author pull requests. The feed never stores the name or the nickname.
type Author struct {
	ID       string
	Nickname string
	Name     string
}

// OrganizationMembers are the authors of one organization; Truncated is true when the page cap cut the list.
type OrganizationMembers struct {
	Authors   []Author
	Truncated bool
}

// AuthorSubscription is one author a token follows.
type AuthorSubscription struct {
	ID        int64
	TokenID   string
	AuthorID  string
	CreatedAt time.Time
}

// NewAuthorSubscriptions asks the store to subscribe a token to authors.
type NewAuthorSubscriptions struct {
	TokenID   string
	AuthorIDs []string
	CreatedAt time.Time
}

// SubscriptionList is everything a token follows.
type SubscriptionList struct {
	Repositories []Subscription
	Authors      []AuthorSubscription
}

// AuthorLookup is the outcome of resolving one typed value. Zero matches mean unknown, one means found, more mean ambiguous.
// Verified is false only for a stable ID stored without a check.
type AuthorLookup struct {
	Value    string
	Matches  []Author
	Verified bool
}

// AuthorMatch is a typed value with the people it can mean.
type AuthorMatch struct {
	Query      string
	Candidates []Author
}

// TargetClaim asks a target to deliver its pull requests to a token from the stored repositories, except those of the excluded repositories.
// StoredRepositories is the one snapshot of stored repositories that the fetch also used for the excluded ones.
type TargetClaim struct {
	TokenID              string
	DeliveredAt          time.Time
	StoredRepositories   []string
	ExcludedRepositories []string
}

// TargetSinceQuery asks a target for its pull requests from the stored repositories that changed, or reached the token, at or after Since, except those of the excluded repositories.
// StoredRepositories is the one snapshot of stored repositories that the read also used for the excluded ones.
type TargetSinceQuery struct {
	TokenID              string
	Since                time.Time
	StoredRepositories   []string
	ExcludedRepositories []string
}

// AuthorClaim asks the store to mark the pull requests of the authors delivered to a token and return the newly claimed ones.
type AuthorClaim struct {
	TokenID      string
	AuthorIDs    []string
	Repositories []string
	DeliveredAt  time.Time
}

// AuthorSinceQuery asks for the pull requests of the authors that changed, or reached the token, at or after Since.
type AuthorSinceQuery struct {
	TokenID      string
	AuthorIDs    []string
	Repositories []string
	Since        time.Time
}

// AuthorDirectorySettings are the settings of the author directory.
type AuthorDirectorySettings struct {
	CacheTTL time.Duration
	// RequestTimeout caps one List or ResolveAll call; zero or less means AuthorRequestTimeout.
	RequestTimeout time.Duration
}

// AuthorDirectoryParams are the dependencies of the author directory.
type AuthorDirectoryParams struct {
	Source   AuthorSource
	Catalog  RepositoryCatalog
	Clock    Clock
	Settings AuthorDirectorySettings
	Logger   *slog.Logger
}

// AuthorFeedParams are the dependencies of the author target.
type AuthorFeedParams struct {
	AuthorSubscriptions AuthorSubscriptionStore
	PullRequests        PullRequestStore
	Deliveries          DeliveryStore
	Catalog             RepositoryCatalog
}

// RoutesParams are the dependencies of the feed routes.
type RoutesParams struct {
	Subscriptions Subscriptions
	PullRequests  PullRequests
	Authors       AuthorDirectory
	Logger        *slog.Logger
}
