package domain

import (
	"context"

	validationdomain "github.com/mptooling/notifycat/internal/validation/domain"
)

// Doctor runs the preflight checks and returns one Section per group. A non-empty
// target additionally validates that repository against Slack/GitHub.
type Doctor interface {
	Run(ctx context.Context, target string) []Section
}

// AuthorDirectoryProbe checks that the agent API can read the people of the
// mapped organizations. It never returns a failing result: an unreadable
// directory limits author subscriptions and nothing else.
type AuthorDirectoryProbe interface {
	Check(ctx context.Context) validationdomain.CheckResult
}
