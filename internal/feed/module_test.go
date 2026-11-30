package feed

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"gorm.io/gorm"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
	"github.com/mptooling/notifycat/internal/platform/persistence"
	routingdomain "github.com/mptooling/notifycat/internal/routing/domain"
)

type noMappings struct{}

func (noMappings) Entries() []routingdomain.Entry { return nil }

type noPartyRules struct{}

func (noPartyRules) HasPartyPathRules(string) bool { return false }

func (noPartyRules) PartySettings(string, []string) routingdomain.PartySettings {
	return routingdomain.PartySettings{}
}

func graphInputs(db *gorm.DB) fx.Option {
	return fx.Provide(
		func() *persistence.FeedSubscriptions { return persistence.NewFeedSubscriptions(db) },
		func() *persistence.FeedAuthorSubscriptions { return persistence.NewFeedAuthorSubscriptions(db) },
		func() *persistence.FeedPullRequests { return persistence.NewFeedPullRequests(db) },
		func() *persistence.FeedDeliveries { return persistence.NewFeedDeliveries(db) },
		func() *persistence.FeedFetches { return persistence.NewFeedFetches(db) },
		func() routingdomain.EntryLister { return noMappings{} },
		func() routingdomain.PartyRules { return noPartyRules{} },
		func() routingdomain.ChangedFilesReader { return nil },
		func() domain.AuthorSource { return infrastructure.NewGitHubAuthorSource() },
		func() domain.AuthorDirectorySettings { return domain.AuthorDirectorySettings{} },
		func() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) },
	)
}

func TestModule_GraphResolves(t *testing.T) {
	db := persistence.NewTestDB(t)

	app := fx.New(
		Module,
		fx.NopLogger,
		graphInputs(db),
		fx.Invoke(func(domain.Subscriptions, domain.PullRequests, domain.Recorder, domain.PullRequestCleaner, domain.FetchStore, domain.PartySettingsResolver, domain.AuthorDirectory) {
		}),
	)

	assert.NoError(t, app.Err())
}

func TestModule_ProvidesTheAuthorTarget(t *testing.T) {
	db := persistence.NewTestDB(t)
	var params pullRequestsParams

	app := fx.New(
		Module,
		fx.NopLogger,
		graphInputs(db),
		fx.Invoke(func(provided pullRequestsParams) { params = provided }),
	)
	require.NoError(t, app.Err())

	targets := make([]domain.SubscriptionTarget, 0, len(params.Targets))
	for _, target := range params.Targets {
		targets = append(targets, target.Target())
	}
	assert.Equal(t, []domain.SubscriptionTarget{domain.SubscriptionTargetAuthor}, targets)
}

func TestModule_GivesTheDirectoryToTheSubscriptions(t *testing.T) {
	db := persistence.NewTestDB(t)
	var subscriptions domain.Subscriptions

	app := fx.New(
		Module,
		fx.NopLogger,
		graphInputs(db),
		fx.Populate(&subscriptions),
	)
	require.NoError(t, app.Err())

	require.NotPanics(t, func() {
		_, err := subscriptions.Add(context.Background(),
			domain.Subscriber{TokenID: "token-1", User: "alice"},
			domain.SubscriptionRequest{Authors: []string{"bob"}})
		var unknown *domain.UnknownAuthorsError
		assert.ErrorAs(t, err, &unknown, "with no mapped organization the directory resolves nobody")
	}, "a subscriptions use case without the directory dereferences nil")
}
