package infrastructure_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	accessdomain "github.com/mptooling/notifycat/internal/access/domain"
	"github.com/mptooling/notifycat/internal/feed/domain"
	"github.com/mptooling/notifycat/internal/feed/infrastructure"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type fakeSubscriptions struct {
	subscriptions       []domain.Subscription
	authorSubscriptions []domain.AuthorSubscription
	available           domain.ConfiguredRepositories
	err                 error
	listCalls           int
	addCalls            int
	removeCalls         int
	availableCalls      int
	gotSubscriber       domain.Subscriber
	gotRequest          domain.SubscriptionRequest
	gotChange           domain.TypeChange
	changeCalls         int
	gotID               int64

	removeAuthorCalls int
	gotAuthorID       int64

	addDeadline    time.Time
	addHasDeadline bool
}

func (fake *fakeSubscriptions) List(_ context.Context, subscriber domain.Subscriber) (domain.SubscriptionList, error) {
	fake.listCalls++
	fake.gotSubscriber = subscriber
	return domain.SubscriptionList{Repositories: fake.subscriptions, Authors: fake.authorSubscriptions}, fake.err
}

func (fake *fakeSubscriptions) Add(ctx context.Context, subscriber domain.Subscriber, request domain.SubscriptionRequest) (domain.SubscriptionList, error) {
	fake.addCalls++
	fake.addDeadline, fake.addHasDeadline = ctx.Deadline()
	fake.gotSubscriber = subscriber
	fake.gotRequest = request
	return domain.SubscriptionList{Repositories: fake.subscriptions, Authors: fake.authorSubscriptions}, fake.err
}

func (fake *fakeSubscriptions) ChangeType(_ context.Context, subscriber domain.Subscriber, change domain.TypeChange) (domain.SubscriptionList, error) {
	fake.changeCalls++
	fake.gotSubscriber = subscriber
	fake.gotChange = change
	return domain.SubscriptionList{Repositories: fake.subscriptions, Authors: fake.authorSubscriptions}, fake.err
}

func (fake *fakeSubscriptions) Remove(_ context.Context, subscriber domain.Subscriber, id int64) error {
	fake.removeCalls++
	fake.gotSubscriber = subscriber
	fake.gotID = id
	return fake.err
}

func (fake *fakeSubscriptions) RemoveAuthor(_ context.Context, subscriber domain.Subscriber, id int64) error {
	fake.removeAuthorCalls++
	fake.gotSubscriber = subscriber
	fake.gotAuthorID = id
	return fake.err
}

func (fake *fakeSubscriptions) Available() domain.ConfiguredRepositories {
	fake.availableCalls++
	return fake.available
}

type fakePullRequests struct {
	pullRequests  []domain.PullRequest
	err           error
	nextCalls     int
	sinceCalls    int
	gotSubscriber domain.Subscriber
	gotSince      time.Time
}

func (fake *fakePullRequests) Next(_ context.Context, subscriber domain.Subscriber) ([]domain.PullRequest, error) {
	fake.nextCalls++
	fake.gotSubscriber = subscriber
	return fake.pullRequests, fake.err
}

func (fake *fakePullRequests) Since(_ context.Context, subscriber domain.Subscriber, since time.Time) ([]domain.PullRequest, error) {
	fake.sinceCalls++
	fake.gotSubscriber = subscriber
	fake.gotSince = since
	return fake.pullRequests, fake.err
}

type fakeAuthorDirectory struct {
	listed       []domain.Author
	cached       map[string]domain.Author
	err          error
	listCalls    int
	resolveCalls int
	gotQuery     string
	cachedCalls  int
	gotCachedIDs []string

	waitsForDeadline bool
}

func (fake *fakeAuthorDirectory) List(ctx context.Context, query string) ([]domain.Author, error) {
	fake.listCalls++
	fake.gotQuery = query
	if fake.waitsForDeadline {
		select {
		case <-ctx.Done():
			return nil, domain.ErrAuthorDirectoryUnavailable
		case <-time.After(2 * time.Second):
		}
	}
	return fake.listed, fake.err
}

func (fake *fakeAuthorDirectory) Resolve(context.Context, string) (domain.AuthorLookup, error) {
	fake.resolveCalls++
	return domain.AuthorLookup{}, errors.New("the handler never resolves a value")
}

func (fake *fakeAuthorDirectory) ResolveAll(context.Context, []string) ([]domain.AuthorLookup, error) {
	fake.resolveCalls++
	return nil, errors.New("the handler never resolves a value")
}

func (fake *fakeAuthorDirectory) Cached(ids []string) map[string]domain.Author {
	fake.cachedCalls++
	fake.gotCachedIDs = ids
	found := map[string]domain.Author{}
	for _, id := range ids {
		if author, ok := fake.cached[id]; ok {
			found[id] = author
		}
	}
	return found
}

type feedFixture struct {
	subscriptions *fakeSubscriptions
	authors       *fakeAuthorDirectory
	pullRequests  *fakePullRequests
	logs          *bytes.Buffer
	mux           *http.ServeMux
}

func newFeedFixture() feedFixture {
	return newFeedFixtureWithAuthorTimeout(domain.AuthorRequestTimeout)
}

func newFeedFixtureWithAuthorTimeout(authorRequestTimeout time.Duration) feedFixture {
	fixture := feedFixture{
		subscriptions: &fakeSubscriptions{},
		authors:       &fakeAuthorDirectory{},
		pullRequests:  &fakePullRequests{},
		logs:          &bytes.Buffer{},
		mux:           http.NewServeMux(),
	}
	logger := slog.New(slog.NewTextHandler(fixture.logs, nil))
	for _, route := range infrastructure.NewRoutes(domain.RoutesParams{
		Subscriptions: fixture.subscriptions,
		PullRequests:  fixture.pullRequests,
		Authors:       fixture.authors,
		Logger:        logger,

		AuthorRequestTimeout: authorRequestTimeout,
	}) {
		fixture.mux.Handle(route.Pattern, route.Handler)
	}
	return fixture
}

func (fixture feedFixture) do(method, target, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequestWithContext(context.Background(), method, target, strings.NewReader(body))
	request = request.WithContext(accessdomain.WithPrincipal(request.Context(), accessdomain.Principal{TokenID: "t1", User: "alice"}))
	recorder := httptest.NewRecorder()
	fixture.mux.ServeHTTP(recorder, request)
	return recorder
}

var aliceSubscriber = domain.Subscriber{TokenID: "t1", User: "alice"}
