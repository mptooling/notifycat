package runtime

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	feeddomain "github.com/mptooling/notifycat/internal/feed/domain"
	feedinfra "github.com/mptooling/notifycat/internal/feed/infrastructure"
	"github.com/mptooling/notifycat/internal/kernel"
	notificationapp "github.com/mptooling/notifycat/internal/notification/application"
	"github.com/mptooling/notifycat/internal/platform/config"
	routingdomain "github.com/mptooling/notifycat/internal/routing/domain"
)

var (
	errSlack  = errors.New("slack unavailable")
	errRecord = errors.New("database is locked")
)

type callLog struct {
	calls []string
}

func (log *callLog) add(call string) {
	log.calls = append(log.calls, call)
}

type fakeEventDispatcher struct {
	err error
	log *callLog
}

func (dispatcher *fakeEventDispatcher) Dispatch(context.Context, kernel.Event) error {
	if dispatcher.log != nil {
		dispatcher.log.add("dispatch")
	}
	return dispatcher.err
}

type fakeRecorder struct {
	err           error
	log           *callLog
	recorded      []kernel.Event
	contextErrors []error
	deadlines     []time.Time
}

func (recorder *fakeRecorder) Record(ctx context.Context, event kernel.Event) error {
	if recorder.log != nil {
		recorder.log.add("record")
	}
	recorder.recorded = append(recorder.recorded, event)
	recorder.contextErrors = append(recorder.contextErrors, ctx.Err())
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
		recorder.deadlines = append(recorder.deadlines, deadline)
	}
	return recorder.err
}

type fakeCleaner struct {
	removed int
	err     error
	calls   []string
}

func (cleaner *fakeCleaner) RemoveAll(context.Context) (int, error) {
	cleaner.calls = append(cleaner.calls, "remove_all")
	return cleaner.removed, cleaner.err
}

func (cleaner *fakeCleaner) RemoveUnconfigured(context.Context) (int, error) {
	cleaner.calls = append(cleaner.calls, "remove_unconfigured")
	return cleaner.removed, cleaner.err
}

type fakeSubscriptionCleaner struct {
	removed feeddomain.RemovedSubscriptions
	err     error
	calls   int
}

func (cleaner *fakeSubscriptionCleaner) RemoveUnconfigured(context.Context) (feeddomain.RemovedSubscriptions, error) {
	cleaner.calls++
	return cleaner.removed, cleaner.err
}

func updatedEvent() kernel.Event {
	return kernel.Event{
		Provider:   kernel.ProviderGitHub,
		Kind:       kernel.KindUpdated,
		Repository: "acme/api",
		PR:         kernel.PR{Number: 42, HeadSHA: "bbb"},
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRecordingDispatcher_RecordErrorKeepsDispatchResult(t *testing.T) {
	var logged bytes.Buffer
	calls := &callLog{}
	dispatcher := &recordingDispatcher{
		next:     &fakeEventDispatcher{log: calls},
		recorder: &fakeRecorder{err: errRecord, log: calls},
		logger:   slog.New(slog.NewTextHandler(&logged, nil)),
	}

	err := dispatcher.Dispatch(context.Background(), updatedEvent())

	require.NoError(t, err, "a record failure never changes the webhook response")
	assert.Equal(t, []string{"dispatch", "record"}, calls.calls, "the notification runs before the record")
	assert.Contains(t, logged.String(), `level=WARN msg="feed pull request not recorded"`)
	assert.Contains(t, logged.String(), "repository=acme/api")
	assert.Contains(t, logged.String(), "pr=42")
	assert.Contains(t, logged.String(), "kind=updated")
	assert.Contains(t, logged.String(), `err="database is locked"`)
}

func TestRecordingDispatcher_RecordsWhenDispatchFails(t *testing.T) {
	calls := &callLog{}
	recorder := &fakeRecorder{log: calls}
	dispatcher := &recordingDispatcher{
		next:     &fakeEventDispatcher{err: errSlack, log: calls},
		recorder: recorder,
		logger:   discardLogger(),
	}

	err := dispatcher.Dispatch(context.Background(), updatedEvent())

	require.ErrorIs(t, err, errSlack)
	assert.Equal(t, []kernel.Event{updatedEvent()}, recorder.recorded)
	assert.Equal(t, []string{"dispatch", "record"}, calls.calls)
}

func TestRecordingDispatcher_DispatchAndRecordBothFailReturnsDispatchError(t *testing.T) {
	calls := &callLog{}
	dispatcher := &recordingDispatcher{
		next:     &fakeEventDispatcher{err: errSlack, log: calls},
		recorder: &fakeRecorder{err: errRecord, log: calls},
		logger:   discardLogger(),
	}

	err := dispatcher.Dispatch(context.Background(), updatedEvent())

	require.ErrorIs(t, err, errSlack)
	assert.NotErrorIs(t, err, errRecord, "a record failure never replaces the notification error")
	assert.Equal(t, []string{"dispatch", "record"}, calls.calls)
}

func TestRecordingDispatcher_RecordsWithoutCancel(t *testing.T) {
	recorder := &fakeRecorder{}
	dispatcher := &recordingDispatcher{
		next:     &fakeEventDispatcher{},
		recorder: recorder,
		logger:   discardLogger(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dispatchedAt := time.Now()

	err := dispatcher.Dispatch(ctx, updatedEvent())

	require.NoError(t, err)
	assert.Equal(t, []error{nil}, recorder.contextErrors, "a client that hangs up must not abort the record")
	require.Len(t, recorder.deadlines, 1, "a slow store must not hold the webhook response forever")
	assert.WithinDuration(t, dispatchedAt.Add(feeddomain.RecordTimeout), recorder.deadlines[0], time.Second)
}

func TestBuildWebhookDispatcher_DisabledReturnsPlainDispatcher(t *testing.T) {
	plain := notificationapp.NewDispatcher(discardLogger(), nil)

	built := buildWebhookDispatcher(config.Config{AgentAPIEnabled: false}, plain, &fakeRecorder{}, discardLogger())

	assert.Same(t, plain, built)
}

func TestCleanFeed_PullRequests(t *testing.T) {
	testCases := []struct {
		name            string
		agentAPIEnabled bool
		removed         int
		err             error
		wantCall        string
		wantLog         string
	}{
		{
			name: "agent API off removes every pull request", removed: 2, wantCall: "remove_all",
			wantLog: `level=INFO msg="feed pull requests removed" count=2 reason=agent_api_off`,
		},
		{
			name: "agent API on removes unmapped repositories", agentAPIEnabled: true, removed: 1, wantCall: "remove_unconfigured",
			wantLog: `level=INFO msg="feed pull requests removed" count=1 reason=unmapped`,
		},
		{
			name: "a failure only warns", agentAPIEnabled: true, err: errRecord, wantCall: "remove_unconfigured",
			wantLog: `level=WARN msg="feed cleanup failed" err="database is locked"`,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var logged bytes.Buffer
			cleaner := &fakeCleaner{removed: testCase.removed, err: testCase.err}

			cleanFeed(config.Config{AgentAPIEnabled: testCase.agentAPIEnabled}, cleaner, &fakeSubscriptionCleaner{}, slog.New(slog.NewTextHandler(&logged, nil)))

			assert.Equal(t, []string{testCase.wantCall}, cleaner.calls)
			assert.Contains(t, logged.String(), testCase.wantLog)
		})
	}
}

func TestCleanFeed_NothingRemovedLogsNothing(t *testing.T) {
	var logged bytes.Buffer
	cleaner := &fakeCleaner{}

	cleanFeed(config.Config{AgentAPIEnabled: true}, cleaner, &fakeSubscriptionCleaner{}, slog.New(slog.NewTextHandler(&logged, nil)))

	assert.Equal(t, []string{"remove_unconfigured"}, cleaner.calls)
	assert.Empty(t, logged.String())
}

func TestCleanFeed_Subscriptions(t *testing.T) {
	testCases := []struct {
		name            string
		agentAPIEnabled bool
		removed         feeddomain.RemovedSubscriptions
		err             error
		wantLog         string
	}{
		{name: "agent API on", agentAPIEnabled: true, removed: feeddomain.RemovedSubscriptions{Count: 2, Repositories: []string{"a/b", "c/d"}}, wantLog: `level=INFO msg="feed subscriptions removed" count=2 reason=unmapped repositories="[a/b c/d]"`},
		{name: "agent API off", removed: feeddomain.RemovedSubscriptions{Count: 3, Repositories: []string{"e/f"}}, wantLog: `level=INFO msg="feed subscriptions removed" count=3 reason=unmapped repositories=[e/f]`},
		{name: "a failure only warns", err: errRecord, wantLog: `level=WARN msg="feed cleanup failed" err="database is locked"`},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			var logged bytes.Buffer
			subscriptions := &fakeSubscriptionCleaner{removed: testCase.removed, err: testCase.err}

			cleanFeed(config.Config{AgentAPIEnabled: testCase.agentAPIEnabled}, &fakeCleaner{}, subscriptions, slog.New(slog.NewTextHandler(&logged, nil)))

			assert.Equal(t, 1, subscriptions.calls, "subscriptions are cleaned on every start")
			assert.Contains(t, logged.String(), testCase.wantLog)
		})
	}
}

func TestCleanFeed_PullRequestFailureDoesNotSkipSubscriptions(t *testing.T) {
	subscriptions := &fakeSubscriptionCleaner{}

	cleanFeed(config.Config{AgentAPIEnabled: true}, &fakeCleaner{err: errRecord}, subscriptions, discardLogger())

	assert.Equal(t, 1, subscriptions.calls)
}

func TestCleanFeed_SubscriptionFailureDoesNotSkipPullRequests(t *testing.T) {
	pullRequests := &fakeCleaner{}

	cleanFeed(config.Config{AgentAPIEnabled: true}, pullRequests, &fakeSubscriptionCleaner{err: errRecord}, discardLogger())

	assert.Equal(t, []string{"remove_unconfigured"}, pullRequests.calls)
}

func partyMappings() map[string]routingdomain.Org {
	return map[string]routingdomain.Org{"acme": {"api": routingdomain.RepoConfig{Channel: "C123ABCDE"}}}
}

func TestBuildProvider_GlobalPartySettings(t *testing.T) {
	cfg := config.Config{PartyReviewers: 2, PartyDeadline: 30 * time.Minute, Mappings: partyMappings()}

	provider := buildProvider(cfg, discardLogger())

	assert.Equal(t, routingdomain.PartySettings{Reviewers: 2, Deadline: 30 * time.Minute}, provider.PartySettings("acme/api", nil))
}

func TestBuildProvider_ZeroPartySettingsUseTheDefaults(t *testing.T) {
	provider := buildProvider(config.Config{Mappings: partyMappings()}, discardLogger())

	assert.Equal(t, routingdomain.PartySettings{Reviewers: routingdomain.DefaultPartyReviewers, Deadline: routingdomain.DefaultPartyDeadline}, provider.PartySettings("acme/api", nil))
}

func TestProvideAuthorSource(t *testing.T) {
	membersServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"values":[{"user":{"account_id":"557058:abc","nickname":"alice"}}]}`)
	}))
	t.Cleanup(membersServer.Close)
	const bitbucketAccountID = "557058:0b1c2d3e-4f50-6172-8394-a5b6c7d8e9f0"
	testCases := []struct {
		name              string
		cfg               config.Config
		wantType          feeddomain.AuthorSource
		sampleID          string
		wantForm          feeddomain.AuthorIDForm
		wantMembersReason feeddomain.AuthorSourceFailure
	}{
		{
			name: "bitbucket with a token reads the workspace",
			cfg: config.Config{
				GitProvider: kernel.ProviderBitbucket, BitbucketToken: config.Secret("token"),
				BitbucketBaseURL: membersServer.URL,
			},
			wantType: &feedinfra.BitbucketAuthorSource{},
			sampleID: bitbucketAccountID,
			wantForm: feeddomain.AuthorIDFormStable,
		},
		{
			name:              "bitbucket without a token reports no_token",
			cfg:               config.Config{GitProvider: kernel.ProviderBitbucket},
			wantType:          &feedinfra.BitbucketAuthorSource{},
			sampleID:          "{0b1c2d3e-4f50-6172-8394-a5b6c7d8e9f0}",
			wantForm:          feeddomain.AuthorIDFormAlias,
			wantMembersReason: feeddomain.AuthorSourceFailureNoToken,
		},
		{
			name:              "github is the placeholder source",
			cfg:               config.Config{GitProvider: kernel.ProviderGitHub, GitHubToken: config.Secret("token")},
			wantType:          &feedinfra.GitHubAuthorSource{},
			sampleID:          "12345",
			wantForm:          feeddomain.AuthorIDFormStable,
			wantMembersReason: feeddomain.AuthorSourceFailureNotSupported,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := provideAuthorSource(&http.Client{Timeout: time.Second}, testCase.cfg)
			_, err := source.Members(context.Background(), "workspace")

			assert.IsType(t, testCase.wantType, source)
			assert.Equal(t, testCase.wantForm, source.IDForm(testCase.sampleID))
			if testCase.wantMembersReason == "" {
				require.NoError(t, err)
				return
			}
			var sourceErr *feeddomain.AuthorSourceError
			require.ErrorAs(t, err, &sourceErr)
			assert.Equal(t, testCase.wantMembersReason, sourceErr.Reason)
		})
	}
}

func TestProvideAuthorDirectorySettings(t *testing.T) {
	settings := provideAuthorDirectorySettings(config.Config{AuthorCacheTTL: 90 * time.Minute})

	assert.Equal(t, 90*time.Minute, settings.CacheTTL)
}

func TestAuthorRequestTimeoutEndsBeforeTheServerWriteTimeout(t *testing.T) {
	server := newHardenedServer(":0", http.NewServeMux())

	assert.Less(t, feeddomain.AuthorRequestTimeout, server.WriteTimeout, "the client gets a 503 before the server closes the connection")
}
