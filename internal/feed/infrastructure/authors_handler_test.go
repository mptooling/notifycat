package infrastructure_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

func TestAuthorsHandler_ListPassesTheQuery(t *testing.T) {
	testCases := []struct {
		name      string
		target    string
		wantQuery string
	}{
		{name: "with a query", target: "/api/v1/authors?q=ali%20ce", wantQuery: "ali ce"},
		{name: "without a query", target: "/api/v1/authors", wantQuery: ""},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.authors.listed = []domain.Author{
				{ID: "557058:aaa", Nickname: "alice", Name: "Alice Doe"},
				{ID: "557058:bbb"},
			}

			recorder := fixture.do(http.MethodGet, testCase.target, "")

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.JSONEq(t, `{"authors":[{"id":"557058:aaa","nickname":"alice","name":"Alice Doe"},{"id":"557058:bbb"}]}`, recorder.Body.String())
			assert.Equal(t, testCase.wantQuery, fixture.authors.gotQuery)
			assert.Zero(t, fixture.authors.resolveCalls, "listing only reads")
		})
	}
}

func TestAuthorsHandler_ListWithNoMatchIsEmptyArray(t *testing.T) {
	fixture := newFeedFixture()

	recorder := fixture.do(http.MethodGet, "/api/v1/authors?q=zzz", "")

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"authors":[]}`, recorder.Body.String())
}

func TestAuthorsHandler_UnavailableIs503(t *testing.T) {
	fixture := newFeedFixture()
	fixture.authors.err = domain.ErrAuthorDirectoryUnavailable

	recorder := fixture.do(http.MethodGet, "/api/v1/authors?q=alice", "")

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.JSONEq(t, `{"error":"author_directory_unavailable"}`, recorder.Body.String())
	assert.NotContains(t, fixture.logs.String(), "alice", "the typed query never reaches a log")
}

func TestAuthorsHandler_OtherFailureIs500AndLogged(t *testing.T) {
	fixture := newFeedFixture()
	fixture.authors.err = assert.AnError

	recorder := fixture.do(http.MethodGet, "/api/v1/authors", "")

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.JSONEq(t, `{"error":"internal_error"}`, recorder.Body.String())
	assert.Contains(t, fixture.logs.String(), "agent api request failed")
}

func TestAuthorsHandler_NoStore(t *testing.T) {
	testCases := []struct {
		name string
		err  error
	}{
		{name: "ok"},
		{name: "unavailable", err: domain.ErrAuthorDirectoryUnavailable},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newFeedFixture()
			fixture.authors.err = testCase.err

			recorder := fixture.do(http.MethodGet, "/api/v1/authors", "")

			assert.Equal(t, "no-store", recorder.Header().Get("Cache-Control"))
		})
	}
}

func TestAuthorsHandler_NoPrincipalIs401(t *testing.T) {
	fixture := newFeedFixture()
	request := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/authors", nil)
	recorder := httptest.NewRecorder()

	fixture.mux.ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.JSONEq(t, `{"error":"unauthorized"}`, recorder.Body.String())
	assert.Zero(t, fixture.authors.listCalls)
}

func TestAuthorsHandler_SlowDirectoryGives503(t *testing.T) {
	fixture := newFeedFixtureWithAuthorTimeout(20 * time.Millisecond)
	fixture.authors.waitsForDeadline = true
	started := time.Now()

	recorder := fixture.do(http.MethodGet, "/api/v1/authors", "")

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.JSONEq(t, `{"error":"author_directory_unavailable"}`, recorder.Body.String())
	assert.Less(t, time.Since(started), time.Second, "the request ends at its deadline")
}
