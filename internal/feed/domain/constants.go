package domain

import "time"

// RecordTimeout caps how long a webhook waits for the feed record.
const RecordTimeout = 3 * time.Second

// PartyFilesReadTimeout caps how long the party settings wait for the changed files of a pull request.
const PartyFilesReadTimeout = 2 * time.Second

// AwayAfter is how long a party member stays a candidate after its last fetch.
const AwayAfter = 24 * time.Hour

// FetchResolution is how old a stored fetch time must be before a fetch writes a new one.
const FetchResolution = time.Minute

// Feed limits, the repository name rule, routes and parameter names.
const (
	AllRepositories                = "*"
	MaxSubscriptionsPerToken       = 200
	MaxAuthorSubscriptionsPerToken = 200
	MaxAuthorsPerRequest           = 50
	MaxRequestBodyBytes            = 16 << 10
	RepositoryNamePattern          = `^[a-z0-9._-]+/[a-z0-9._-]+$`

	ListSubscriptionsPattern   = "GET /api/v1/subs"
	AddSubscriptionsPattern    = "POST /api/v1/subs"
	ChangeSubscriptionsPattern = "PATCH /api/v1/subs"
	RemoveSubscriptionPattern  = "DELETE /api/v1/subs/{id}"
	PullRequestsPattern        = "GET /api/v1/subs/prs"
	RepositoriesPattern        = "GET /api/v1/repos"
	SubscriptionIDPathValue    = "id"
	SinceQueryParameter        = "since"

	AuthorsPattern                  = "GET /api/v1/authors"
	RemoveAuthorSubscriptionPattern = "DELETE /api/v1/subs/authors/{id}"
	AuthorQueryParameter            = "q"
	EmailSeparator                  = "@"
)

// EmailFilterCheckAddress is an address under the reserved .invalid domain that no member can have.
// A members filter that returns anybody for it was not applied.
const EmailFilterCheckAddress = "notifycat-filter-check@example.invalid"

// AuthorRequestTimeout caps how long one List or ResolveAll call of the author directory waits for the git host.
const AuthorRequestTimeout = 10 * time.Second

// AuthorDirectoryRefreshTimeout caps one shared refresh of an organization's member list.
const AuthorDirectoryRefreshTimeout = time.Minute

// AuthorDirectoryParallelReads caps how many organizations one directory call reads from the git host at the same time.
const AuthorDirectoryParallelReads = 4

// AuthorDirectoryRetryInterval is how long the author directory waits before it asks the host again after a failed refresh.
const AuthorDirectoryRetryInterval = time.Minute

// DayLayout formats the day of the party loads.
const DayLayout = "2006-01-02"
