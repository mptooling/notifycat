package infrastructure_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

func sampleSubscriptions() []domain.Subscription {
	return []domain.Subscription{{ID: 17, TokenID: "t1", Repository: "acme/api", Type: domain.SubscriptionTypeSolo, CreatedAt: time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)}}
}

const sampleSubscriptionsJSON = `{"subscriptions":[{"id":17,"repository":"acme/api","type":"solo","created_at":"2026-10-28T09:00:00Z"}],"authors":[]}`

func TestSubs_List(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.subscriptions = sampleSubscriptions()

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, sampleSubscriptionsJSON, recorder.Body.String())
	assert.Equal(t, aliceSubscriber, fixture.subscriptions.gotSubscriber)
}

func TestSubs_ListShowsType(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.subscriptions = []domain.Subscription{{ID: 1, Repository: "acme/api", Type: domain.SubscriptionTypeParty}}

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"subscriptions":[{"id":1,"repository":"acme/api","type":"party","created_at":"0001-01-01T00:00:00Z"}],"authors":[]}`, recorder.Body.String())
}

func TestSubs_List_EmptyIsEmptyArray(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"subscriptions":[],"authors":[]}`, recorder.Body.String())
}

func TestSubs_Add(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.subscriptions = sampleSubscriptions()

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"repositories":["acme/api","acme/web"]}`)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, sampleSubscriptionsJSON, recorder.Body.String())
	assert.Equal(t, domain.SubscriptionRequest{Repositories: []string{"acme/api", "acme/web"}}, fixture.subscriptions.gotRequest)
	assert.Equal(t, aliceSubscriber, fixture.subscriptions.gotSubscriber)
}

func TestSubs_AddPassesType(t *testing.T) {
	testCases := []struct {
		name     string
		body     string
		wantType domain.SubscriptionType
	}{
		{name: "party", body: `{"repositories":["acme/api"],"type":"party"}`, wantType: domain.SubscriptionTypeParty},
		{name: "absent", body: `{"repositories":["acme/api"]}`, wantType: ""},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()

			recorder := fixture.do(http.MethodPost, "/api/v1/subs", testCase.body)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.Equal(t, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Type: testCase.wantType}, fixture.subscriptions.gotRequest)
		})
	}
}

func TestSubs_Add_InvalidTypeIs400(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = domain.ErrInvalidType

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"repositories":["acme/api"],"type":"team"}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"invalid_type"}`, recorder.Body.String())
}

func TestSubs_Change(t *testing.T) {
	testCases := []struct {
		name       string
		body       string
		wantChange domain.TypeChange
	}{
		{name: "every subscription", body: `{"type":"party"}`, wantChange: domain.TypeChange{Type: domain.SubscriptionTypeParty}},
		{
			name: "named repositories", body: `{"repositories":["Acme/API"],"type":"solo"}`,
			wantChange: domain.TypeChange{Repositories: []string{"Acme/API"}, Type: domain.SubscriptionTypeSolo},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.subscriptions = sampleSubscriptions()

			recorder := fixture.do(http.MethodPatch, "/api/v1/subs", testCase.body)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.JSONEq(t, sampleSubscriptionsJSON, recorder.Body.String())
			assert.Equal(t, testCase.wantChange, fixture.subscriptions.gotChange)
			assert.Equal(t, aliceSubscriber, fixture.subscriptions.gotSubscriber)
		})
	}
}

func TestSubs_Change_BadRequests(t *testing.T) {
	testCases := []struct {
		name            string
		body            string
		useCaseErr      error
		wantBody        string
		wantChange      domain.TypeChange
		wantChangeCalls int
	}{
		{name: "missing type", body: `{"repositories":["acme/api"]}`, useCaseErr: domain.ErrInvalidType, wantChangeCalls: 1, wantBody: `{"error":"invalid_type"}`, wantChange: domain.TypeChange{Repositories: []string{"acme/api"}}},
		{name: "unknown type", body: `{"type":"team"}`, useCaseErr: domain.ErrInvalidType, wantChangeCalls: 1, wantBody: `{"error":"invalid_type"}`, wantChange: domain.TypeChange{Type: "team"}},
		{name: "unknown field", body: `{"type":"party","extra":1}`, wantBody: `{"error":"invalid_body"}`},
		{name: "not json", body: `nope`, wantBody: `{"error":"invalid_body"}`},
		{
			name: "empty repositories", body: `{"repositories":[],"type":"party"}`, useCaseErr: domain.ErrNoRepositories, wantBody: `{"error":"invalid_body"}`,
			wantChange: domain.TypeChange{Repositories: []string{}, Type: domain.SubscriptionTypeParty}, wantChangeCalls: 1,
		},
		{name: "null repositories", body: `{"repositories":null,"type":"party"}`, wantBody: `{"error":"invalid_body"}`},
		{name: "repositories not a list", body: `{"repositories":"acme/api","type":"party"}`, wantBody: `{"error":"invalid_body"}`},
		{name: "trailing data", body: `{"type":"party"} x`, wantBody: `{"error":"invalid_body"}`},
		{
			name: "not subscribed", body: `{"repositories":["acme/web"],"type":"party"}`,
			useCaseErr: &domain.NotSubscribedError{Repositories: []string{"acme/web"}},
			wantBody:   `{"error":"not_subscribed","repositories":["acme/web"]}`, wantChangeCalls: 1,
			wantChange: domain.TypeChange{Repositories: []string{"acme/web"}, Type: domain.SubscriptionTypeParty},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.err = testCase.useCaseErr

			recorder := fixture.do(http.MethodPatch, "/api/v1/subs", testCase.body)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.JSONEq(t, testCase.wantBody, recorder.Body.String())
			assert.Empty(t, fixture.logs.String(), "client errors are not logged")
			assert.Equal(t, testCase.wantChangeCalls, fixture.subscriptions.changeCalls)
			if testCase.wantChangeCalls > 0 {
				assert.Equal(t, testCase.wantChange, fixture.subscriptions.gotChange)
			}
		})
	}
}

func TestSubs_Add_BadRequests(t *testing.T) {
	testCases := []struct {
		name       string
		body       string
		useCaseErr error
		wantBody   string
	}{
		{name: "not json", body: "not json", wantBody: `{"error":"invalid_body"}`},
		{name: "unknown field", body: `{"repositories":["acme/api"],"extra":1}`, wantBody: `{"error":"invalid_body"}`},
		{name: "trailing garbage", body: `{"repositories":["acme/api"]} x`, wantBody: `{"error":"invalid_body"}`},
		{name: "too large", body: `{"repositories":["` + strings.Repeat("a", domain.MaxRequestBodyBytes) + `"]}`, wantBody: `{"error":"invalid_body"}`},
		{name: "no repositories", body: `{"repositories":[]}`, useCaseErr: domain.ErrNoRepositories, wantBody: `{"error":"invalid_body"}`},
		{
			name:       "unknown repository",
			body:       `{"repositories":["acme/nope"]}`,
			useCaseErr: &domain.UnknownRepositoriesError{Repositories: []string{"acme/nope"}},
			wantBody:   `{"error":"unknown_repository","repositories":["acme/nope"]}`,
		},
		{name: "too many", body: `{"repositories":["acme/api"]}`, useCaseErr: domain.ErrTooManySubscriptions, wantBody: `{"error":"too_many_subscriptions"}`},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.err = testCase.useCaseErr

			recorder := fixture.do(http.MethodPost, "/api/v1/subs", testCase.body)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.JSONEq(t, testCase.wantBody, recorder.Body.String())
			assert.Empty(t, fixture.logs.String(), "client errors are not logged")
		})
	}
}

func TestSubs_Remove(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodDelete, "/api/v1/subs/17", "")

	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Equal(t, int64(17), fixture.subscriptions.gotID)
	assert.Equal(t, aliceSubscriber, fixture.subscriptions.gotSubscriber)
}

func TestSubs_Remove_UnknownIs404(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = domain.ErrSubscriptionNotFound

	recorder := fixture.do(http.MethodDelete, "/api/v1/subs/17", "")

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.JSONEq(t, `{"error":"not_found"}`, recorder.Body.String())
}

func TestSubs_Remove_InvalidIDIs404WithoutUseCase(t *testing.T) {
	testCases := []struct{ name, rawID string }{
		{name: "not a number", rawID: "abc"},
		{name: "zero", rawID: "0"},
		{name: "negative", rawID: "-1"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()

			recorder := fixture.do(http.MethodDelete, "/api/v1/subs/"+testCase.rawID, "")

			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.JSONEq(t, `{"error":"not_found"}`, recorder.Body.String())
			assert.Zero(t, fixture.subscriptions.removeCalls)
		})
	}
}

func TestSubs_UseCaseFailureIs500AndLogged(t *testing.T) {
	testCases := []struct{ name, method, target, body string }{
		{name: "list", method: http.MethodGet, target: "/api/v1/subs"},
		{name: "add", method: http.MethodPost, target: "/api/v1/subs", body: `{"repositories":["acme/api"]}`},
		{name: "change", method: http.MethodPatch, target: "/api/v1/subs", body: `{"type":"party"}`},
		{name: "remove", method: http.MethodDelete, target: "/api/v1/subs/17"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.err = assert.AnError

			recorder := fixture.do(testCase.method, testCase.target, testCase.body)

			assert.Equal(t, http.StatusInternalServerError, recorder.Code)
			assert.JSONEq(t, `{"error":"internal_error"}`, recorder.Body.String())
			assert.Contains(t, fixture.logs.String(), "agent api request failed")
		})
	}
}

func TestSubs_Add_WrappedUnknownRepositoriesIs400WithList(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = fmt.Errorf("x: %w", &domain.UnknownRepositoriesError{Repositories: []string{"acme/nope"}})

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"repositories":["acme/nope"]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"unknown_repository","repositories":["acme/nope"]}`, recorder.Body.String())
}

func TestSubs_NoPrincipalIs401(t *testing.T) {
	testCases := []struct{ name, method, target, body string }{
		{name: "list", method: http.MethodGet, target: "/api/v1/subs"},
		{name: "add", method: http.MethodPost, target: "/api/v1/subs", body: `{"repositories":["acme/api"]}`},
		{name: "change", method: http.MethodPatch, target: "/api/v1/subs", body: `{"type":"party"}`},
		{name: "remove", method: http.MethodDelete, target: "/api/v1/subs/17"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			request := httptest.NewRequestWithContext(context.Background(), testCase.method, testCase.target, strings.NewReader(testCase.body))
			recorder := httptest.NewRecorder()

			fixture.mux.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusUnauthorized, recorder.Code)
			assert.JSONEq(t, `{"error":"unauthorized"}`, recorder.Body.String())
			assert.Zero(t, fixture.subscriptions.listCalls+fixture.subscriptions.addCalls+fixture.subscriptions.changeCalls+fixture.subscriptions.removeCalls)
		})
	}
}

func TestSubsHandler_ListKeepsTheSubscriptionsShape(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.subscriptions = []domain.Subscription{{ID: 17, TokenID: "t1", Repository: "acme/api", Type: domain.SubscriptionTypeSolo, CreatedAt: time.Date(2026, 10, 27, 16, 40, 12, 0, time.UTC)}}

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"subscriptions":[{"id":17,"repository":"acme/api","type":"solo","created_at":"2026-10-27T16:40:12Z"}],"authors":[]}`, recorder.Body.String())
	assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
}

func TestSubsHandler_ListAddsCachedNames(t *testing.T) {
	fixture := newFeedFixture()
	createdAt := time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC)
	fixture.subscriptions.authorSubscriptions = []domain.AuthorSubscription{
		{ID: 3, TokenID: "t1", AuthorID: "557058:aaa", CreatedAt: createdAt},
		{ID: 4, TokenID: "t1", AuthorID: "557058:bbb", CreatedAt: createdAt},
	}
	fixture.authors.cached = map[string]domain.Author{"557058:aaa": {ID: "557058:aaa", Nickname: "alice", Name: "Alice Doe"}}

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"subscriptions":[],"authors":[
		{"id":3,"author_id":"557058:aaa","nickname":"alice","name":"Alice Doe","created_at":"2026-11-02T08:30:00Z"},
		{"id":4,"author_id":"557058:bbb","created_at":"2026-11-02T08:30:00Z"}
	]}`, recorder.Body.String())
	assert.Equal(t, []string{"557058:aaa", "557058:bbb"}, fixture.authors.gotCachedIDs)
	assert.Zero(t, fixture.authors.listCalls+fixture.authors.resolveCalls, "names come from the cache, never from the git host")
}

func TestSubsHandler_ListWithoutAuthorsDoesNotAskTheDirectory(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodGet, "/api/v1/subs", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Zero(t, fixture.authors.cachedCalls)
}

func TestSubsHandler_AuthorsAreListedByAddAndChange(t *testing.T) {
	testCases := []struct {
		name, method, body string
	}{
		{name: "add", method: http.MethodPost, body: `{"authors":["alice"]}`},
		{name: "change", method: http.MethodPatch, body: `{"type":"party"}`},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.authorSubscriptions = []domain.AuthorSubscription{{ID: 3, AuthorID: "557058:aaa", CreatedAt: time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC)}}
			fixture.authors.cached = map[string]domain.Author{"557058:aaa": {ID: "557058:aaa", Nickname: "alice"}}

			recorder := fixture.do(testCase.method, "/api/v1/subs", testCase.body)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.JSONEq(t, `{"subscriptions":[],"authors":[{"id":3,"author_id":"557058:aaa","nickname":"alice","created_at":"2026-11-02T08:30:00Z"}]}`, recorder.Body.String())
		})
	}
}

func TestSubsHandler_AddAuthorsOnly(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["alice","557058:bbb"]}`)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, domain.SubscriptionRequest{Authors: []string{"alice", "557058:bbb"}}, fixture.subscriptions.gotRequest)
	assert.Equal(t, aliceSubscriber, fixture.subscriptions.gotSubscriber)
}

func TestSubsHandler_AddPassesRepositoriesAndAuthorsTogether(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"repositories":["acme/api"],"type":"party","authors":["alice"]}`)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Type: domain.SubscriptionTypeParty, Authors: []string{"alice"}}, fixture.subscriptions.gotRequest)
}

func TestSubsHandler_AddUnknownAuthor(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = fmt.Errorf("add: %w", &domain.UnknownAuthorsError{Authors: []string{"nobody", "ghost"}})

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["nobody","ghost"]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"unknown_author","authors":["nobody","ghost"]}`, recorder.Body.String())
	assert.Empty(t, fixture.logs.String(), "a typed value never reaches a log")
}

func TestSubsHandler_AddAmbiguousAuthor(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = &domain.AmbiguousAuthorsError{Matches: []domain.AuthorMatch{{
		Query: "alex",
		Candidates: []domain.Author{
			{ID: "557058:aaa", Nickname: "alex1", Name: "Alex One"},
			{ID: "557058:bbb", Nickname: "alex2"},
		},
	}}}

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["alex"]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"ambiguous_author","matches":[{"query":"alex","candidates":[
		{"id":"557058:aaa","nickname":"alex1","name":"Alex One"},
		{"id":"557058:bbb","nickname":"alex2"}
	]}]}`, recorder.Body.String())
	assert.Empty(t, fixture.logs.String(), "a typed value, nickname or name never reaches a log")
}

func TestSubsHandler_AddDirectoryUnavailableIs503(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = fmt.Errorf("resolve: %w", domain.ErrAuthorDirectoryUnavailable)

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["alice"]}`)

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.JSONEq(t, `{"error":"author_directory_unavailable"}`, recorder.Body.String())
	assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
}

func TestSubsHandler_AddTooManyAuthors(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = domain.ErrTooManyAuthorSubscriptions

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["alice"]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"too_many_subscriptions"}`, recorder.Body.String())
}

func TestSubsHandler_ChangeRefusesAuthors(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodPatch, "/api/v1/subs", `{"type":"party","authors":["alice"]}`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.JSONEq(t, `{"error":"invalid_body"}`, recorder.Body.String())
	assert.Zero(t, fixture.subscriptions.changeCalls)
}

func TestSubsHandler_RemoveAuthor(t *testing.T) {
	testCases := []struct {
		name         string
		rawID        string
		useCaseErr   error
		wantStatus   int
		wantBody     string
		wantCalls    int
		wantAuthorID int64
	}{
		{name: "removed", rawID: "7", wantStatus: http.StatusNoContent, wantCalls: 1, wantAuthorID: 7},
		{name: "not a number", rawID: "abc", wantStatus: http.StatusNotFound, wantBody: `{"error":"not_found"}`},
		{name: "zero", rawID: "0", wantStatus: http.StatusNotFound, wantBody: `{"error":"not_found"}`},
		{name: "negative", rawID: "-3", wantStatus: http.StatusNotFound, wantBody: `{"error":"not_found"}`},
		{name: "decimal", rawID: "1.5", wantStatus: http.StatusNotFound, wantBody: `{"error":"not_found"}`},
		{name: "unknown or another token's", rawID: "7", useCaseErr: domain.ErrSubscriptionNotFound, wantStatus: http.StatusNotFound, wantBody: `{"error":"not_found"}`, wantCalls: 1, wantAuthorID: 7},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.subscriptions.err = testCase.useCaseErr

			recorder := fixture.do(http.MethodDelete, "/api/v1/subs/authors/"+testCase.rawID, "")

			assert.Equal(t, testCase.wantStatus, recorder.Code)
			if testCase.wantBody != "" {
				assert.JSONEq(t, testCase.wantBody, recorder.Body.String())
			}
			assert.Equal(t, testCase.wantCalls, fixture.subscriptions.removeAuthorCalls)
			assert.Equal(t, testCase.wantAuthorID, fixture.subscriptions.gotAuthorID)
			assert.Zero(t, fixture.subscriptions.removeCalls, "the repository remove is never reached")
			assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
		})
	}
}

func TestSubsHandler_RemoveAuthorFailureIs500AndLogged(t *testing.T) {
	fixture := newFeedFixture()
	fixture.subscriptions.err = assert.AnError

	recorder := fixture.do(http.MethodDelete, "/api/v1/subs/authors/7", "")

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.JSONEq(t, `{"error":"internal_error"}`, recorder.Body.String())
	assert.Contains(t, fixture.logs.String(), "agent api request failed")
}

func TestSubsHandler_RemoveAuthorNoPrincipalIs401(t *testing.T) {
	fixture := newFeedFixture()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/api/v1/subs/authors/7", nil)
	recorder := httptest.NewRecorder()

	fixture.mux.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Zero(t, fixture.subscriptions.removeAuthorCalls)
}

func TestSubsHandler_AddRunsUnderTheAuthorDeadline(t *testing.T) {
	const authorRequestTimeout = time.Minute
	fixture := newFeedFixtureWithAuthorTimeout(authorRequestTimeout)
	started := time.Now()

	recorder := fixture.do(http.MethodPost, "/api/v1/subs", `{"authors":["alice"]}`)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.True(t, fixture.subscriptions.addHasDeadline)
	assert.WithinDuration(t, started.Add(authorRequestTimeout), fixture.subscriptions.addDeadline, time.Second)
}
