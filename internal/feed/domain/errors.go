package domain

import (
	"errors"
	"fmt"
	"strings"
)

// Feed sentinel errors.
var (
	ErrSubscriptionNotFound = errors.New("feed: subscription not found")
	ErrTooManySubscriptions = errors.New("feed: too many subscriptions")
	ErrNoRepositories       = errors.New("feed: no repositories")
	ErrInvalidType          = errors.New("feed: invalid subscription type")
	ErrMalformedRepository  = errors.New("feed: repository is not owner/name")

	ErrAuthorDirectoryUnavailable = errors.New("feed: author directory unavailable")
	ErrTooManyAuthorSubscriptions = errors.New("feed: too many author subscriptions")
)

// NotSubscribedError lists named repositories the token does not follow.
type NotSubscribedError struct {
	Repositories []string
}

func (notSubscribed *NotSubscribedError) Error() string {
	return "feed: not subscribed: " + strings.Join(notSubscribed.Repositories, ", ")
}

// UnknownRepositoriesError lists requested repositories that are not configured.
type UnknownRepositoriesError struct {
	Repositories []string
}

func (unknown *UnknownRepositoriesError) Error() string {
	return "feed: unknown repositories: " + strings.Join(unknown.Repositories, ", ")
}

// UnknownAuthorsError lists typed author values that match nobody. Its text carries no typed value, so a log of it cannot leak one.
type UnknownAuthorsError struct {
	Authors []string
}

func (unknown *UnknownAuthorsError) Error() string {
	return fmt.Sprintf("feed: unknown authors: %d typed values match nobody", len(unknown.Authors))
}

// AmbiguousAuthorsError lists typed author values that match more than one person. Its text carries no typed value or candidate.
type AmbiguousAuthorsError struct {
	Matches []AuthorMatch
}

func (ambiguous *AmbiguousAuthorsError) Error() string {
	return fmt.Sprintf("feed: ambiguous authors: %d typed values match several people", len(ambiguous.Matches))
}

// AuthorSourceError says why the git host could not give the authors of an organization. It never carries a response body.
type AuthorSourceError struct {
	Organization string
	Reason       AuthorSourceFailure
	Status       int
}

func (sourceErr *AuthorSourceError) Error() string {
	return fmt.Sprintf("feed: author source %s: %s (%d)", sourceErr.Organization, sourceErr.Reason, sourceErr.Status)
}
