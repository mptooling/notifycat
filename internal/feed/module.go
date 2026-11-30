// Package feed wires the feed domain — agent subscriptions and the open pull
// request list — into an fx module. This file is the only fx-aware part of the domain.
package feed

import (
	"log/slog"

	"go.uber.org/fx"

	"github.com/mptooling/notifycat/internal/feed/application"
	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
	"github.com/mptooling/notifycat/internal/platform/httpx"
)

// Module binds the feed ports to their adapters and the use cases. It
// expects the composition root to supply *persistence.FeedSubscriptions, *persistence.FeedAuthorSubscriptions,
// *persistence.FeedPullRequests, *persistence.FeedDeliveries, *persistence.FeedFetches,
// routingdomain.EntryLister, routingdomain.PartyRules, routingdomain.ChangedFilesReader
// (nil when no read token is set), domain.AuthorSource, domain.AuthorDirectorySettings and a *slog.Logger.
var Module = fx.Module("feed",
	fx.Provide(
		fx.Annotate(infrastructure.NewSubscriptionRepo, fx.As(new(domain.SubscriptionStore))),
		fx.Annotate(infrastructure.NewAuthorSubscriptionRepo, fx.As(new(domain.AuthorSubscriptionStore))),
		fx.Annotate(infrastructure.NewPullRequestRepo, fx.As(new(domain.PullRequestStore))),
		fx.Annotate(infrastructure.NewDeliveryRepo, fx.As(new(domain.DeliveryStore))),
		fx.Annotate(infrastructure.NewFetchRepo, fx.As(new(domain.FetchStore))),
		fx.Annotate(infrastructure.NewRoutingPartySettings, fx.As(new(domain.PartySettingsResolver))),
		fx.Annotate(infrastructure.NewRoutingCatalog, fx.As(new(domain.RepositoryCatalog))),
		fx.Annotate(infrastructure.NewSystemClock, fx.As(new(domain.Clock))),
		fx.Annotate(provideAuthorDirectory, fx.As(new(domain.AuthorDirectory))),
		fx.Annotate(provideAuthorFeed, fx.As(new(domain.TargetFeed)), fx.ResultTags(`group:"feed_targets"`)),
		fx.Annotate(provideSubscriptions, fx.As(new(domain.Subscriptions))),
		fx.Annotate(providePullRequests, fx.As(new(domain.PullRequests))),
		fx.Annotate(provideRecorder, fx.As(new(domain.Recorder))),
		fx.Annotate(application.NewPullRequestCleaner, fx.As(new(domain.PullRequestCleaner))),
		fx.Annotate(application.NewSubscriptionCleaner, fx.As(new(domain.SubscriptionCleaner))),
		fx.Annotate(application.NewTurnPolicy, fx.As(new(domain.TurnPolicy))),
	),
)

type subscriptionsParams struct {
	fx.In
	Subscriptions       domain.SubscriptionStore
	AuthorSubscriptions domain.AuthorSubscriptionStore
	Authors             domain.AuthorDirectory
	Catalog             domain.RepositoryCatalog
	Clock               domain.Clock
	Logger              *slog.Logger
}

func provideSubscriptions(params subscriptionsParams) *application.Subscriptions {
	return application.NewSubscriptions(domain.SubscriptionsParams{
		Subscriptions:       params.Subscriptions,
		AuthorSubscriptions: params.AuthorSubscriptions,
		Authors:             params.Authors,
		Catalog:             params.Catalog,
		Clock:               params.Clock,
		Logger:              params.Logger,
	})
}

type pullRequestsParams struct {
	fx.In
	Subscriptions domain.SubscriptionStore
	Targets       []domain.TargetFeed `group:"feed_targets"`
	PullRequests  domain.PullRequestStore
	Deliveries    domain.DeliveryStore
	Fetches       domain.FetchStore
	Catalog       domain.RepositoryCatalog
	Clock         domain.Clock
	Logger        *slog.Logger
}

func providePullRequests(params pullRequestsParams) *application.PullRequests {
	return application.NewPullRequests(domain.PullRequestsParams{
		Subscriptions: params.Subscriptions,
		Targets:       params.Targets,
		PullRequests:  params.PullRequests,
		Deliveries:    params.Deliveries,
		Fetches:       params.Fetches,
		Catalog:       params.Catalog,
		Clock:         params.Clock,
		Logger:        params.Logger,
	})
}

type recorderParams struct {
	fx.In
	PullRequests  domain.PullRequestStore
	Catalog       domain.RepositoryCatalog
	Clock         domain.Clock
	PartySettings domain.PartySettingsResolver
}

func provideRecorder(params recorderParams) *application.Recorder {
	return application.NewRecorder(domain.RecorderParams{
		PullRequests:  params.PullRequests,
		Catalog:       params.Catalog,
		Clock:         params.Clock,
		PartySettings: params.PartySettings,
	})
}

type authorDirectoryParams struct {
	fx.In
	Source   domain.AuthorSource
	Catalog  domain.RepositoryCatalog
	Clock    domain.Clock
	Settings domain.AuthorDirectorySettings
	Logger   *slog.Logger
}

func provideAuthorDirectory(params authorDirectoryParams) *application.AuthorDirectory {
	return application.NewAuthorDirectory(domain.AuthorDirectoryParams{
		Source:   params.Source,
		Catalog:  params.Catalog,
		Clock:    params.Clock,
		Settings: params.Settings,
		Logger:   params.Logger,
	})
}

type authorFeedParams struct {
	fx.In
	AuthorSubscriptions domain.AuthorSubscriptionStore
	PullRequests        domain.PullRequestStore
	Deliveries          domain.DeliveryStore
	Catalog             domain.RepositoryCatalog
}

func provideAuthorFeed(params authorFeedParams) *application.AuthorFeed {
	return application.NewAuthorFeed(domain.AuthorFeedParams{
		AuthorSubscriptions: params.AuthorSubscriptions,
		PullRequests:        params.PullRequests,
		Deliveries:          params.Deliveries,
		Catalog:             params.Catalog,
	})
}

type routesParams struct {
	fx.In
	Subscriptions domain.Subscriptions
	PullRequests  domain.PullRequests
	Authors       domain.AuthorDirectory
	Logger        *slog.Logger
}

// NewRoutes builds the agent feed routes from the use cases of the module.
func NewRoutes(params routesParams) []httpx.Route {
	return infrastructure.NewRoutes(domain.RoutesParams{
		Subscriptions: params.Subscriptions,
		PullRequests:  params.PullRequests,
		Authors:       params.Authors,
		Logger:        params.Logger,

		AuthorRequestTimeout: domain.AuthorRequestTimeout,
	})
}
