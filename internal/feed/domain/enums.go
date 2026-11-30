package domain

// ErrorCode is the machine-readable code in an HTTP error body.
type ErrorCode string

// HTTP error codes.
const (
	ErrorCodeUnauthorized         ErrorCode = "unauthorized"
	ErrorCodeInvalidBody          ErrorCode = "invalid_body"
	ErrorCodeUnknownRepository    ErrorCode = "unknown_repository"
	ErrorCodeTooManySubscriptions ErrorCode = "too_many_subscriptions"
	ErrorCodeInvalidType          ErrorCode = "invalid_type"
	ErrorCodeNotSubscribed        ErrorCode = "not_subscribed"
	ErrorCodeInvalidSince         ErrorCode = "invalid_since"
	ErrorCodeNotFound             ErrorCode = "not_found"
	ErrorCodeInternal             ErrorCode = "internal_error"
	ErrorCodeMethodNotAllowed     ErrorCode = "method_not_allowed"

	ErrorCodeUnknownAuthor              ErrorCode = "unknown_author"
	ErrorCodeAmbiguousAuthor            ErrorCode = "ambiguous_author"
	ErrorCodeAuthorDirectoryUnavailable ErrorCode = "author_directory_unavailable"
)

// CleanupReason says why stored pull requests or subscriptions were removed at startup.
type CleanupReason string

// Startup cleanup reasons.
const (
	CleanupReasonAgentAPIOff CleanupReason = "agent_api_off"
	CleanupReasonUnmapped    CleanupReason = "unmapped"
)

// SubscriptionType says whether a subscription receives every pull request or shares review turns with a party.
type SubscriptionType string

// Subscription types.
const (
	SubscriptionTypeSolo  SubscriptionType = "solo"
	SubscriptionTypeParty SubscriptionType = "party"
)

// Valid reports whether the type is one of the known subscription types.
func (subscriptionType SubscriptionType) Valid() bool {
	return subscriptionType == SubscriptionTypeSolo || subscriptionType == SubscriptionTypeParty
}

// SubscriptionTarget says what a subscription follows.
type SubscriptionTarget string

// Subscription targets.
const (
	SubscriptionTargetRepository SubscriptionTarget = "repository"
	SubscriptionTargetAuthor     SubscriptionTarget = "author"
)

// AuthorSourceFailure says why the git host could not give the authors of an organization.
type AuthorSourceFailure string

// Author source failures.
const (
	AuthorSourceFailureNoToken       AuthorSourceFailure = "no_token"
	AuthorSourceFailureUnauthorized  AuthorSourceFailure = "unauthorized"
	AuthorSourceFailureForbidden     AuthorSourceFailure = "forbidden"
	AuthorSourceFailureNotFound      AuthorSourceFailure = "not_found"
	AuthorSourceFailureRequestFailed AuthorSourceFailure = "request_failed"
	AuthorSourceFailureNotSupported  AuthorSourceFailure = "not_supported"
)

// AuthorIDForm says how the git host treats a typed value as an author ID.
type AuthorIDForm int

// Author ID forms.
const (
	// AuthorIDFormNone means the value is not an author ID.
	AuthorIDFormNone AuthorIDForm = iota
	// AuthorIDFormStable means the value is the author ID the feed stores, so it is stored as it is.
	AuthorIDFormStable
	// AuthorIDFormAlias means the value names an author by another ID, for example a Bitbucket {uuid}, so it is looked up first.
	AuthorIDFormAlias
)
