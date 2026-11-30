package infrastructure_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
)

func TestNewRoutes_Patterns(t *testing.T) {
	routes := infrastructure.NewRoutes(domain.RoutesParams{
		Subscriptions: &fakeSubscriptions{},
		PullRequests:  &fakePullRequests{},
		Authors:       &fakeAuthorDirectory{},
		Logger:        discardLogger(),
	})

	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		patterns = append(patterns, route.Pattern)
	}

	assert.ElementsMatch(t, []string{
		domain.ListSubscriptionsPattern,
		domain.AddSubscriptionsPattern,
		domain.ChangeSubscriptionsPattern,
		domain.RemoveSubscriptionPattern,
		domain.PullRequestsPattern,
		domain.RepositoriesPattern,
		domain.AuthorsPattern,
		domain.RemoveAuthorSubscriptionPattern,
	}, patterns)
}

func TestRoutes_AuthorRoutesDoNotShadowTheRepositoryDelete(t *testing.T) {
	testCases := []struct {
		name                  string
		target                string
		wantRemoveCalls       int
		wantRemoveAuthorCalls int
		wantID                int64
	}{
		{name: "repository subscription", target: "/api/v1/subs/7", wantRemoveCalls: 1, wantID: 7},
		{name: "author subscription", target: "/api/v1/subs/authors/7", wantRemoveAuthorCalls: 1, wantID: 7},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()

			recorder := fixture.do(http.MethodDelete, testCase.target, "")

			require.Equal(t, http.StatusNoContent, recorder.Code)
			assert.Equal(t, testCase.wantRemoveCalls, fixture.subscriptions.removeCalls)
			assert.Equal(t, testCase.wantRemoveAuthorCalls, fixture.subscriptions.removeAuthorCalls)
			if testCase.wantRemoveCalls > 0 {
				assert.Equal(t, testCase.wantID, fixture.subscriptions.gotID)
			} else {
				assert.Equal(t, testCase.wantID, fixture.subscriptions.gotAuthorID)
			}
		})
	}
}
