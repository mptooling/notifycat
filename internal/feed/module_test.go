package feed_test

import (
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/fx"

	"github.com/mptooling/notifycat/internal/feed"
	"github.com/mptooling/notifycat/internal/feed/domain"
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

func TestModule_GraphResolves(t *testing.T) {
	db := persistence.NewTestDB(t)

	app := fx.New(
		feed.Module,
		fx.NopLogger,
		fx.Provide(
			func() *persistence.FeedSubscriptions { return persistence.NewFeedSubscriptions(db) },
			func() *persistence.FeedAuthorSubscriptions { return persistence.NewFeedAuthorSubscriptions(db) },
			func() *persistence.FeedPullRequests { return persistence.NewFeedPullRequests(db) },
			func() *persistence.FeedDeliveries { return persistence.NewFeedDeliveries(db) },
			func() *persistence.FeedFetches { return persistence.NewFeedFetches(db) },
			func() routingdomain.EntryLister { return noMappings{} },
			func() routingdomain.PartyRules { return noPartyRules{} },
			func() routingdomain.ChangedFilesReader { return nil },
			func() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) },
		),
		fx.Invoke(func(domain.Subscriptions, domain.PullRequests, domain.Recorder, domain.PullRequestCleaner, domain.FetchStore, domain.PartySettingsResolver) {
		}),
	)

	assert.NoError(t, app.Err())
}
