package infrastructure

import (
	"log/slog"
	"net/http"
	"time"

	accessdomain "github.com/mptooling/notifycat/internal/access/domain"
	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/platform/httpx"
)

// NewRoutes returns the agent feed routes; the caller guards them with the bearer middleware.
func NewRoutes(params domain.RoutesParams) []httpx.Route {
	subscriptionsHandler := &subsHandler{
		subscriptions:        params.Subscriptions,
		authors:              params.Authors,
		logger:               params.Logger,
		authorRequestTimeout: params.AuthorRequestTimeout,
	}
	pullRequestsHandler := &prsHandler{pullRequests: params.PullRequests, logger: params.Logger}
	repositoriesHandler := &reposHandler{subscriptions: params.Subscriptions}
	authorsHandler := &authorsHandler{authors: params.Authors, logger: params.Logger, authorRequestTimeout: params.AuthorRequestTimeout}
	return []httpx.Route{
		{Pattern: domain.ListSubscriptionsPattern, Handler: http.HandlerFunc(subscriptionsHandler.list)},
		{Pattern: domain.AddSubscriptionsPattern, Handler: http.HandlerFunc(subscriptionsHandler.add)},
		{Pattern: domain.ChangeSubscriptionsPattern, Handler: http.HandlerFunc(subscriptionsHandler.change)},
		{Pattern: domain.RemoveSubscriptionPattern, Handler: http.HandlerFunc(subscriptionsHandler.remove)},
		{Pattern: domain.PullRequestsPattern, Handler: http.HandlerFunc(pullRequestsHandler.list)},
		{Pattern: domain.RepositoriesPattern, Handler: http.HandlerFunc(repositoriesHandler.list)},
		{Pattern: domain.AuthorsPattern, Handler: http.HandlerFunc(authorsHandler.list)},
		{Pattern: domain.RemoveAuthorSubscriptionPattern, Handler: http.HandlerFunc(subscriptionsHandler.removeAuthor)},
	}
}

func subscriberFrom(request *http.Request) (domain.Subscriber, bool) {
	principal, ok := accessdomain.PrincipalFrom(request.Context())
	if !ok {
		return domain.Subscriber{}, false
	}
	return domain.Subscriber{TokenID: principal.TokenID, User: principal.User}, true
}

func writeUnauthorized(w http.ResponseWriter) {
	httpx.WriteError(w, http.StatusUnauthorized, string(domain.ErrorCodeUnauthorized))
}

func writeInternal(w http.ResponseWriter, request *http.Request, logger *slog.Logger, err error) {
	logger.ErrorContext(request.Context(), "agent api request failed", "err", err)
	httpx.WriteError(w, http.StatusInternalServerError, string(domain.ErrorCodeInternal))
}

func formatTime(moment time.Time) string {
	return moment.UTC().Format(time.RFC3339)
}
