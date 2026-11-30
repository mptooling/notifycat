package application_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mptooling/notifycat/internal/feed/domain"
)

var now = time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

const tokenID = "fedcba9876543210fedcba9876543210"

var subscriber = domain.Subscriber{TokenID: tokenID, User: "alice"}

type fakeSubscriptionStore struct {
	subscriptions []domain.Subscription
	addCalls      []domain.NewSubscriptions
	setTypeCalls  []domain.TypeChange
	setTypeErr    error
	deleteErr     error
	listErr       error
	addErr        error
	addWait       time.Duration
	nextID        int64

	deletedRepositories   [][]string
	repositoriesErr       error
	deleteRepositoriesErr error
}

func (store *fakeSubscriptionStore) Repositories(context.Context) ([]string, error) {
	if store.repositoriesErr != nil {
		return nil, store.repositoriesErr
	}
	var repositories []string
	for _, subscription := range store.subscriptions {
		if !slices.Contains(repositories, subscription.Repository) {
			repositories = append(repositories, subscription.Repository)
		}
	}
	return repositories, nil
}

func (store *fakeSubscriptionStore) DeleteRepositories(_ context.Context, repositories []string) (int, error) {
	store.deletedRepositories = append(store.deletedRepositories, repositories)
	if store.deleteRepositoriesErr != nil {
		return 0, store.deleteRepositoriesErr
	}
	before := len(store.subscriptions)
	store.subscriptions = slices.DeleteFunc(store.subscriptions, func(subscription domain.Subscription) bool {
		return slices.Contains(repositories, subscription.Repository)
	})
	return before - len(store.subscriptions), nil
}

func (store *fakeSubscriptionStore) seed(repositories ...string) {
	store.seedOfType(domain.SubscriptionTypeSolo, repositories...)
}

func (store *fakeSubscriptionStore) seedOfType(subscriptionType domain.SubscriptionType, repositories ...string) {
	for _, repository := range repositories {
		store.nextID++
		store.subscriptions = append(store.subscriptions, domain.Subscription{
			ID: store.nextID, TokenID: tokenID, Repository: repository, Type: subscriptionType, CreatedAt: now,
		})
	}
}

func (store *fakeSubscriptionStore) List(ctx context.Context, token string) ([]domain.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if store.listErr != nil {
		return nil, store.listErr
	}
	var listed []domain.Subscription
	for _, subscription := range store.subscriptions {
		if subscription.TokenID == token {
			listed = append(listed, subscription)
		}
	}
	return listed, nil
}

func (store *fakeSubscriptionStore) Add(ctx context.Context, request domain.NewSubscriptions) (int, error) {
	store.addCalls = append(store.addCalls, request)
	if err := waitLikeADatabase(ctx, store.addWait); err != nil {
		return 0, err
	}
	if store.addErr != nil {
		return 0, store.addErr
	}
	inserted := 0
	for _, repository := range request.Repositories {
		exists := slices.ContainsFunc(store.subscriptions, func(subscription domain.Subscription) bool {
			return subscription.TokenID == request.TokenID && subscription.Repository == repository
		})
		if exists {
			continue
		}
		store.seedOfType(request.Type, repository)
		inserted++
	}
	return inserted, nil
}

func (store *fakeSubscriptionStore) Delete(_ context.Context, token string, id int64) (domain.Subscription, error) {
	if store.deleteErr != nil {
		return domain.Subscription{}, store.deleteErr
	}
	for index, subscription := range store.subscriptions {
		if subscription.TokenID == token && subscription.ID == id {
			store.subscriptions = slices.Delete(store.subscriptions, index, index+1)
			return subscription, nil
		}
	}
	return domain.Subscription{}, domain.ErrSubscriptionNotFound
}

func (store *fakeSubscriptionStore) SetType(_ context.Context, token string, change domain.TypeChange) (int, error) {
	store.setTypeCalls = append(store.setTypeCalls, change)
	if store.setTypeErr != nil {
		return 0, store.setTypeErr
	}
	changed := 0
	for index, subscription := range store.subscriptions {
		matches := subscription.TokenID == token && (change.Repositories == nil || slices.Contains(change.Repositories, subscription.Repository))
		if matches && subscription.Type != change.Type {
			store.subscriptions[index].Type = change.Type
			changed++
		}
	}
	return changed, nil
}

type deleteCall struct {
	repository string
	number     int
}

type fakePullRequestStore struct {
	upserts               []domain.PullRequest
	deletes               []deleteCall
	repositories          []string
	changed               []domain.PullRequest
	changedCalls          []domain.SinceQuery
	received              []domain.PullRequest
	receivedCalls         []domain.SinceQuery
	deleteAllCalls        int
	deletedRepositories   [][]string
	removedCount          int
	upsertErr             error
	deleteErr             error
	repositoryErr         error
	deleteAllErr          error
	deleteRepositoriesErr error
	stored                *domain.PullRequest
	findErr               error
	findCalls             int
	findKeys              []domain.PullRequestKey
	repositoryReads       int
	laterRepositories     []string
	changedByAuthors      []domain.PullRequest
	changedByAuthorsErr   error
	authorSinceCalls      []domain.AuthorSinceQuery
}

func (store *fakePullRequestStore) Find(_ context.Context, key domain.PullRequestKey) (domain.PullRequest, bool, error) {
	store.findCalls++
	store.findKeys = append(store.findKeys, key)
	if store.findErr != nil {
		return domain.PullRequest{}, false, store.findErr
	}
	if store.stored == nil {
		return domain.PullRequest{}, false, nil
	}
	return *store.stored, true, nil
}

func (store *fakePullRequestStore) ReceivedSince(_ context.Context, query domain.SinceQuery) ([]domain.PullRequest, error) {
	store.receivedCalls = append(store.receivedCalls, query)
	return store.received, nil
}

func (store *fakePullRequestStore) Upsert(_ context.Context, pullRequest domain.PullRequest) error {
	if store.upsertErr != nil {
		return store.upsertErr
	}
	store.upserts = append(store.upserts, pullRequest)
	return nil
}

func (store *fakePullRequestStore) Delete(_ context.Context, repository string, number int) error {
	if store.deleteErr != nil {
		return store.deleteErr
	}
	store.deletes = append(store.deletes, deleteCall{repository: repository, number: number})
	return nil
}

func (store *fakePullRequestStore) DeleteAll(context.Context) (int, error) {
	store.deleteAllCalls++
	if store.deleteAllErr != nil {
		return 0, store.deleteAllErr
	}
	return store.removedCount, nil
}

func (store *fakePullRequestStore) DeleteRepositories(_ context.Context, repositories []string) (int, error) {
	store.deletedRepositories = append(store.deletedRepositories, repositories)
	if store.deleteRepositoriesErr != nil {
		return 0, store.deleteRepositoriesErr
	}
	return store.removedCount, nil
}

func (store *fakePullRequestStore) Repositories(context.Context) ([]string, error) {
	store.repositoryReads++
	if store.repositoryReads > 1 && store.laterRepositories != nil {
		return store.laterRepositories, store.repositoryErr
	}
	return store.repositories, store.repositoryErr
}

func (store *fakePullRequestStore) ChangedSinceByAuthors(_ context.Context, query domain.AuthorSinceQuery) ([]domain.PullRequest, error) {
	store.authorSinceCalls = append(store.authorSinceCalls, query)
	if store.changedByAuthorsErr != nil {
		return nil, store.changedByAuthorsErr
	}
	return store.changedByAuthors, nil
}

func (store *fakePullRequestStore) ChangedSince(_ context.Context, query domain.SinceQuery) ([]domain.PullRequest, error) {
	store.changedCalls = append(store.changedCalls, query)
	return store.changed, nil
}

type callLog struct {
	calls []string
}

func (recorded *callLog) add(call string) {
	if recorded != nil {
		recorded.calls = append(recorded.calls, call)
	}
}

type fakeDeliveryStore struct {
	claims         []domain.Claim
	claimed        []domain.PullRequest
	claimErr       error
	partyClaims    []domain.PartyClaim
	partyResult    domain.PartyClaimResult
	partyErr       error
	authorClaims   []domain.AuthorClaim
	authorClaimed  []domain.PullRequest
	authorClaimErr error
	calls          *callLog
}

func (store *fakeDeliveryStore) Claim(_ context.Context, claim domain.Claim) ([]domain.PullRequest, error) {
	store.calls.add("claim")
	store.claims = append(store.claims, claim)
	if store.claimErr != nil {
		return nil, store.claimErr
	}
	return store.claimed, nil
}

func (store *fakeDeliveryStore) ClaimAuthors(_ context.Context, claim domain.AuthorClaim) ([]domain.PullRequest, error) {
	store.authorClaims = append(store.authorClaims, claim)
	if store.authorClaimErr != nil {
		return nil, store.authorClaimErr
	}
	return store.authorClaimed, nil
}

func (store *fakeDeliveryStore) ClaimParty(_ context.Context, claim domain.PartyClaim) (domain.PartyClaimResult, error) {
	store.calls.add("claim party")
	store.partyClaims = append(store.partyClaims, claim)
	if store.partyErr != nil {
		return domain.PartyClaimResult{}, store.partyErr
	}
	return store.partyResult, nil
}

type fakeAuthorSubscriptionStore struct {
	subscriptions []domain.AuthorSubscription
	addCalls      []domain.NewAuthorSubscriptions
	listErr       error
	addErr        error
	addWait       time.Duration
}

func (store *fakeAuthorSubscriptionStore) seed(token string, authorIDs ...string) {
	for _, authorID := range authorIDs {
		store.subscriptions = append(store.subscriptions, domain.AuthorSubscription{
			ID: int64(len(store.subscriptions) + 1), TokenID: token, AuthorID: authorID, CreatedAt: now,
		})
	}
}

func (store *fakeAuthorSubscriptionStore) List(ctx context.Context, token string) ([]domain.AuthorSubscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if store.listErr != nil {
		return nil, store.listErr
	}
	var listed []domain.AuthorSubscription
	for _, subscription := range store.subscriptions {
		if subscription.TokenID == token {
			listed = append(listed, subscription)
		}
	}
	return listed, nil
}

func (store *fakeAuthorSubscriptionStore) Add(ctx context.Context, request domain.NewAuthorSubscriptions) (int, error) {
	store.addCalls = append(store.addCalls, request)
	if err := waitLikeADatabase(ctx, store.addWait); err != nil {
		return 0, err
	}
	if store.addErr != nil {
		return 0, store.addErr
	}
	inserted := 0
	for _, authorID := range request.AuthorIDs {
		exists := slices.ContainsFunc(store.subscriptions, func(subscription domain.AuthorSubscription) bool {
			return subscription.TokenID == request.TokenID && subscription.AuthorID == authorID
		})
		if exists {
			continue
		}
		store.seed(request.TokenID, authorID)
		inserted++
	}
	return inserted, nil
}

func (store *fakeAuthorSubscriptionStore) Delete(_ context.Context, token string, id int64) (domain.AuthorSubscription, error) {
	for index, subscription := range store.subscriptions {
		if subscription.TokenID == token && subscription.ID == id {
			store.subscriptions = slices.Delete(store.subscriptions, index, index+1)
			return subscription, nil
		}
	}
	return domain.AuthorSubscription{}, domain.ErrSubscriptionNotFound
}

func waitLikeADatabase(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

type fakeAuthorDirectory struct {
	lookups         map[string]domain.AuthorLookup
	resolveErr      error
	resolveCalls    []string
	resolveAllCalls int
}

func (directory *fakeAuthorDirectory) know(typed string, authors ...domain.Author) {
	if directory.lookups == nil {
		directory.lookups = map[string]domain.AuthorLookup{}
	}
	directory.lookups[typed] = domain.AuthorLookup{Value: typed, Matches: authors, Verified: true}
}

func (directory *fakeAuthorDirectory) Resolve(_ context.Context, value string) (domain.AuthorLookup, error) {
	directory.resolveCalls = append(directory.resolveCalls, value)
	if directory.resolveErr != nil {
		return domain.AuthorLookup{}, directory.resolveErr
	}
	lookup, known := directory.lookups[value]
	if !known {
		return domain.AuthorLookup{Value: value, Verified: true}, nil
	}
	return lookup, nil
}

func (directory *fakeAuthorDirectory) ResolveAll(ctx context.Context, values []string) ([]domain.AuthorLookup, error) {
	directory.resolveAllCalls++
	lookups := make([]domain.AuthorLookup, 0, len(values))
	for _, value := range values {
		lookup, err := directory.Resolve(ctx, value)
		if err != nil {
			return nil, err
		}
		lookups = append(lookups, lookup)
	}
	return lookups, nil
}

func (directory *fakeAuthorDirectory) notVerified(stableID string) {
	if directory.lookups == nil {
		directory.lookups = map[string]domain.AuthorLookup{}
	}
	directory.lookups[stableID] = domain.AuthorLookup{Value: stableID, Matches: []domain.Author{{ID: stableID}}}
}

func (*fakeAuthorDirectory) List(context.Context, string) ([]domain.Author, error) {
	return nil, errors.New("not used in this test")
}

func (*fakeAuthorDirectory) Cached([]string) map[string]domain.Author { return nil }

type fakeTargetFeed struct {
	target       domain.SubscriptionTarget
	claims       []domain.TargetClaim
	claimed      []domain.PullRequest
	claimErr     error
	sinceQueries []domain.TargetSinceQuery
	changed      []domain.PullRequest
	sinceErr     error
	calls        *callLog
}

func (target *fakeTargetFeed) Target() domain.SubscriptionTarget { return target.target }

func (target *fakeTargetFeed) Claim(_ context.Context, claim domain.TargetClaim) ([]domain.PullRequest, error) {
	target.calls.add("claim " + string(target.target))
	target.claims = append(target.claims, claim)
	if target.claimErr != nil {
		return nil, target.claimErr
	}
	return target.claimed, nil
}

func (target *fakeTargetFeed) Since(_ context.Context, query domain.TargetSinceQuery) ([]domain.PullRequest, error) {
	target.sinceQueries = append(target.sinceQueries, query)
	if target.sinceErr != nil {
		return nil, target.sinceErr
	}
	return target.changed, nil
}

type fetchRecord struct {
	tokenID   string
	fetchedAt time.Time
}

type fakeFetchStore struct {
	records []fetchRecord
	err     error
	calls   *callLog
}

func (store *fakeFetchStore) Record(_ context.Context, token string, fetchedAt time.Time) error {
	store.calls.add("record fetch")
	if store.err != nil {
		return store.err
	}
	store.records = append(store.records, fetchRecord{tokenID: token, fetchedAt: fetchedAt})
	return nil
}

type fakeCatalog struct {
	repositories  []string
	organizations []string
	calls         int
	returnsInput  bool
}

func (catalog *fakeCatalog) IsConfigured(repository string) bool {
	return slices.Contains(catalog.repositories, repository)
}

func (catalog *fakeCatalog) HasRepositories() bool { return len(catalog.repositories) > 0 }

func (catalog *fakeCatalog) List() domain.ConfiguredRepositories {
	return domain.ConfiguredRepositories{Repositories: catalog.repositories, Organizations: catalog.organizations}
}

func (catalog *fakeCatalog) Configured(repositories []string) []string {
	catalog.calls++
	if catalog.returnsInput {
		return repositories
	}
	var configured []string
	for _, repository := range repositories {
		if catalog.IsConfigured(repository) {
			configured = append(configured, repository)
		}
	}
	return configured
}

type fakePartySettings struct {
	resolution domain.PartyResolution
	// onlyForKey, when set, makes the fake answer any other key with an empty resolution.
	onlyForKey   *domain.PullRequestKey
	calls        int
	keys         []domain.PullRequestKey
	beforeAnswer func()
}

func (resolver *fakePartySettings) Resolve(_ context.Context, key domain.PullRequestKey) domain.PartyResolution {
	resolver.calls++
	if resolver.beforeAnswer != nil {
		resolver.beforeAnswer()
	}
	resolver.keys = append(resolver.keys, key)
	if resolver.onlyForKey != nil && *resolver.onlyForKey != key {
		return domain.PartyResolution{}
	}
	return resolver.resolution
}

type fakeClock struct {
	mutex sync.Mutex
	now   time.Time
	tick  time.Duration
}

func (clock *fakeClock) Now() time.Time {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	current := clock.now
	clock.now = clock.now.Add(clock.tick)
	return current
}

func (clock *fakeClock) advance(duration time.Duration) {
	clock.mutex.Lock()
	defer clock.mutex.Unlock()
	clock.now = clock.now.Add(duration)
}

func captureLogger() (*slog.Logger, *bytes.Buffer) {
	buffer := &bytes.Buffer{}
	return slog.New(slog.NewTextHandler(buffer, nil)), buffer
}

func captureDebugLogger() (*slog.Logger, *bytes.Buffer) {
	buffer := &bytes.Buffer{}
	return slog.New(slog.NewTextHandler(buffer, &slog.HandlerOptions{Level: slog.LevelDebug})), buffer
}

type emailKey struct {
	organization string
	email        string
}

type fakeAuthorSource struct {
	mutex               sync.Mutex
	members             map[string]domain.OrganizationMembers
	membersErr          map[string]error
	users               map[string]domain.Author
	findByIDErr         error
	emailMatches        map[emailKey][]domain.Author
	emailErr            map[string]error
	memberCalls         map[string]int
	findByIDCalls       []string
	findByEmailKey      []emailKey
	releaseMembers      chan struct{}
	membersGates        map[string]chan struct{}
	callWithoutDeadline bool
	findByIDWaits       bool
	nicknames           map[string]domain.Author
	findByNicknameErr   error
	findByNicknameCalls []string
	findByIDDeadlines   []time.Time
}

func newFakeAuthorSource() *fakeAuthorSource {
	return &fakeAuthorSource{
		members:      map[string]domain.OrganizationMembers{},
		membersErr:   map[string]error{},
		users:        map[string]domain.Author{},
		emailMatches: map[emailKey][]domain.Author{},
		emailErr:     map[string]error{},
		memberCalls:  map[string]int{},
		membersGates: map[string]chan struct{}{},
	}
}

func (source *fakeAuthorSource) Members(ctx context.Context, organization string) (domain.OrganizationMembers, error) {
	source.mutex.Lock()
	source.memberCalls[organization]++
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		source.callWithoutDeadline = true
	}
	release := source.releaseMembers
	if gate, gated := source.membersGates[organization]; gated {
		release = gate
	}
	source.mutex.Unlock()
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return domain.OrganizationMembers{}, ctx.Err()
		}
	}
	source.mutex.Lock()
	defer source.mutex.Unlock()
	if err := source.membersErr[organization]; err != nil {
		return domain.OrganizationMembers{}, err
	}
	members, found := source.members[organization]
	if !found {
		return domain.OrganizationMembers{}, &domain.AuthorSourceError{Organization: organization, Reason: domain.AuthorSourceFailureNotFound, Status: 404}
	}
	return members, nil
}

func (source *fakeAuthorSource) FindByID(ctx context.Context, id string) (domain.Author, bool, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.findByIDCalls = append(source.findByIDCalls, id)
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
		source.findByIDDeadlines = append(source.findByIDDeadlines, deadline)
	}
	if source.findByIDWaits {
		<-ctx.Done()
		return domain.Author{}, false, &domain.AuthorSourceError{Reason: domain.AuthorSourceFailureRequestFailed}
	}
	if source.findByIDErr != nil {
		return domain.Author{}, false, source.findByIDErr
	}
	author, found := source.users[id]
	return author, found, nil
}

func (source *fakeAuthorSource) FindByNickname(_ context.Context, nickname string) (domain.Author, bool, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.findByNicknameCalls = append(source.findByNicknameCalls, nickname)
	if source.findByNicknameErr != nil {
		return domain.Author{}, false, source.findByNicknameErr
	}
	author, found := source.nicknames[nickname]
	return author, found, nil
}

func (source *fakeAuthorSource) FindByEmail(_ context.Context, organization, email string) ([]domain.Author, error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	key := emailKey{organization: organization, email: email}
	source.findByEmailKey = append(source.findByEmailKey, key)
	if err := source.emailErr[organization]; err != nil {
		return nil, err
	}
	return source.emailMatches[key], nil
}

func (*fakeAuthorSource) IDForm(value string) domain.AuthorIDForm {
	switch {
	case strings.HasPrefix(value, "557058:"):
		return domain.AuthorIDFormStable
	case strings.HasPrefix(value, "{") && strings.HasSuffix(value, "}"):
		return domain.AuthorIDFormAlias
	default:
		return domain.AuthorIDFormNone
	}
}

func (source *fakeAuthorSource) setMembersErr(organization string, err error) {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	source.membersErr[organization] = err
}

func (source *fakeAuthorSource) gateMembers(t *testing.T, organization string) func() {
	t.Helper()
	gate := make(chan struct{})
	source.mutex.Lock()
	source.membersGates[organization] = gate
	source.mutex.Unlock()
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

func (source *fakeAuthorSource) startedMembersCalls() int {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	started := 0
	for _, calls := range source.memberCalls {
		started += calls
	}
	return started
}

func (source *fakeAuthorSource) membersCallsFor(organization string) int {
	source.mutex.Lock()
	defer source.mutex.Unlock()
	return source.memberCalls[organization]
}
