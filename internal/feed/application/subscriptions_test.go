package application_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mptooling/notifycat/internal/feed/application"
	"github.com/mptooling/notifycat/internal/feed/domain"
)

type subscriptionsFixture struct {
	subscriptions *application.Subscriptions
	repositories  *fakeSubscriptionStore
	authorStore   *fakeAuthorSubscriptionStore
	directory     *fakeAuthorDirectory
	logs          *bytes.Buffer
}

func newSubscriptionsFixture() *subscriptionsFixture {
	return newSubscriptionsFixtureWith(&fakeSubscriptionStore{})
}

func newSubscriptionsFixtureWith(repositories *fakeSubscriptionStore) *subscriptionsFixture {
	logger, buffer := captureLogger()
	fixture := &subscriptionsFixture{
		repositories: repositories,
		authorStore:  &fakeAuthorSubscriptionStore{},
		directory:    &fakeAuthorDirectory{},
		logs:         buffer,
	}
	fixture.subscriptions = application.NewSubscriptions(domain.SubscriptionsParams{
		Subscriptions:       fixture.repositories,
		AuthorSubscriptions: fixture.authorStore,
		Authors:             fixture.directory,
		Catalog:             &fakeCatalog{repositories: []string{"acme/api", "acme/web", "acme/ops"}},
		Clock:               &fakeClock{now: now},
		Logger:              logger,
	})
	return fixture
}

func subscriptionsWithLog(store *fakeSubscriptionStore) (*application.Subscriptions, *bytes.Buffer) {
	fixture := newSubscriptionsFixtureWith(store)
	return fixture.subscriptions, fixture.logs
}

func repositoriesOf(subscriptions []domain.Subscription) []string {
	repositories := make([]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		repositories = append(repositories, subscription.Repository)
	}
	return repositories
}

func TestSubscriptions_Add(t *testing.T) {
	testCases := []struct {
		name         string
		existing     []string
		requested    []string
		wantAdded    []string
		wantListed   []string
		wantAddCalls int
	}{
		{name: "exact repository", requested: []string{"acme/api"}, wantAdded: []string{"acme/api"}, wantListed: []string{"acme/api"}, wantAddCalls: 1},
		{name: "surrounding whitespace trimmed", requested: []string{" acme/api "}, wantAdded: []string{"acme/api"}, wantListed: []string{"acme/api"}, wantAddCalls: 1},
		{name: "all repositories", requested: []string{"*"}, wantAdded: []string{"*"}, wantListed: []string{"*"}, wantAddCalls: 1},
		{name: "stored lower case", requested: []string{"ACME/Api"}, wantAdded: []string{"acme/api"}, wantListed: []string{"acme/api"}, wantAddCalls: 1},
		{name: "duplicates add once", requested: []string{"acme/api", "ACME/API", "acme/api"}, wantAdded: []string{"acme/api"}, wantListed: []string{"acme/api"}, wantAddCalls: 1},
		{name: "already subscribed is kept", existing: []string{"acme/api"}, requested: []string{"acme/api", "acme/web"}, wantAdded: []string{"acme/web"}, wantListed: []string{"acme/api", "acme/web"}, wantAddCalls: 1},
		{name: "only already subscribed", existing: []string{"acme/api"}, requested: []string{"acme/api"}, wantListed: []string{"acme/api"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &fakeSubscriptionStore{}
			store.seed(testCase.existing...)
			subscriptions, _ := subscriptionsWithLog(store)

			listed, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: testCase.requested})

			require.NoError(t, err)
			assert.Equal(t, testCase.wantListed, repositoriesOf(listed.Repositories))
			require.Len(t, store.addCalls, testCase.wantAddCalls)
			if testCase.wantAddCalls == 1 {
				assert.Equal(t, domain.NewSubscriptions{TokenID: tokenID, Repositories: testCase.wantAdded, Type: domain.SubscriptionTypeSolo, CreatedAt: now}, store.addCalls[0])
			}
		})
	}
}

func TestSubscriptions_AddRejects(t *testing.T) {
	testCases := []struct {
		name      string
		existing  int
		requested []string
		wantErr   error
		wantAs    *domain.UnknownRepositoriesError
	}{
		{
			name: "unknown repositories", requested: []string{"Other/X", "acme/api", "acme/nope"},
			wantAs: &domain.UnknownRepositoriesError{Repositories: []string{"acme/nope", "other/x"}},
		},
		{name: "empty list", requested: nil, wantErr: domain.ErrNoRepositories},
		{name: "only blank entries", requested: []string{" ", ""}, wantErr: domain.ErrNoRepositories},
		{name: "all repositories counts as one over the limit", existing: 200, requested: []string{"*"}, wantErr: domain.ErrTooManySubscriptions},
		{name: "too many", existing: 199, requested: []string{"acme/api", "acme/web"}, wantErr: domain.ErrTooManySubscriptions},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &fakeSubscriptionStore{}
			for index := range testCase.existing {
				store.seed("acme/existing-" + string(rune('a'+index%26)) + string(rune('a'+index/26)))
			}
			subscriptions, _ := subscriptionsWithLog(store)

			_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: testCase.requested})

			require.Error(t, err)
			if testCase.wantErr != nil {
				require.ErrorIs(t, err, testCase.wantErr)
			}
			if testCase.wantAs != nil {
				var unknown *domain.UnknownRepositoriesError
				require.ErrorAs(t, err, &unknown)
				assert.Equal(t, testCase.wantAs, unknown)
				assert.NotEmpty(t, unknown.Error())
			}
			assert.Empty(t, store.addCalls, "nothing is added when the request is rejected")
		})
	}
}

func TestSubscriptions_AddAcceptsAtTheLimitWhenOneIsAlreadySubscribed(t *testing.T) {
	store := &fakeSubscriptionStore{}
	for index := range 198 {
		store.seed("acme/existing-" + string(rune('a'+index%26)) + string(rune('a'+index/26)))
	}
	store.seed("acme/api")
	subscriptions, _ := subscriptionsWithLog(store)

	listed, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api", "acme/web"}})

	require.NoError(t, err)
	assert.Len(t, listed.Repositories, domain.MaxSubscriptionsPerToken)
}

func TestSubscriptions_AddAllRepositoriesCountsAsOne(t *testing.T) {
	store := &fakeSubscriptionStore{}
	for index := range 199 {
		store.seed("acme/existing-" + string(rune('a'+index%26)) + string(rune('a'+index/26)))
	}
	subscriptions, _ := subscriptionsWithLog(store)

	listed, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"*"}})

	require.NoError(t, err)
	assert.Len(t, listed.Repositories, domain.MaxSubscriptionsPerToken)
}

func TestSubscriptions_AddLogs(t *testing.T) {
	t.Run("newly added", func(t *testing.T) {
		store := &fakeSubscriptionStore{}
		subscriptions, logs := subscriptionsWithLog(store)

		_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api", "acme/web"}})

		require.NoError(t, err)
		assert.Contains(t, logs.String(), "feed subscriptions added")
		assert.Contains(t, logs.String(), "user=alice")
		assert.Contains(t, logs.String(), "token_id="+tokenID)
		assert.Contains(t, logs.String(), "count=2")
	})

	t.Run("all already subscribed", func(t *testing.T) {
		store := &fakeSubscriptionStore{}
		store.seed("acme/api")
		subscriptions, logs := subscriptionsWithLog(store)

		_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}})

		require.NoError(t, err)
		assert.NotContains(t, logs.String(), "feed subscriptions added")
	})
}

func TestSubscriptions_List(t *testing.T) {
	store := &fakeSubscriptionStore{}
	store.seed("acme/api")
	subscriptions, _ := subscriptionsWithLog(store)

	listed, err := subscriptions.List(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api"}, repositoriesOf(listed.Repositories))
}

func TestSubscriptions_Remove(t *testing.T) {
	t.Run("own subscription", func(t *testing.T) {
		store := &fakeSubscriptionStore{}
		store.seed("acme/api")
		subscriptions, logs := subscriptionsWithLog(store)

		err := subscriptions.Remove(t.Context(), subscriber, 1)

		require.NoError(t, err)
		assert.Contains(t, logs.String(), "feed subscription removed")
		assert.Contains(t, logs.String(), "repository=acme/api")
		assert.Contains(t, logs.String(), "user=alice")
	})

	t.Run("not found", func(t *testing.T) {
		store := &fakeSubscriptionStore{deleteErr: domain.ErrSubscriptionNotFound}
		subscriptions, logs := subscriptionsWithLog(store)

		err := subscriptions.Remove(t.Context(), subscriber, 7)

		require.ErrorIs(t, err, domain.ErrSubscriptionNotFound)
		assert.NotContains(t, logs.String(), "feed subscription removed")
	})

	t.Run("store failure", func(t *testing.T) {
		storeErr := errors.New("boom")
		store := &fakeSubscriptionStore{deleteErr: storeErr}
		subscriptions, _ := subscriptionsWithLog(store)

		err := subscriptions.Remove(t.Context(), subscriber, 7)

		require.ErrorIs(t, err, storeErr)
	})
}

func TestSubscriptions_Available(t *testing.T) {
	subscriptions, _ := subscriptionsWithLog(&fakeSubscriptionStore{})

	available := subscriptions.Available()

	assert.Equal(t, domain.ConfiguredRepositories{Repositories: []string{"acme/api", "acme/web", "acme/ops"}}, available)
}

func TestSubscriptions_AddStoresTheType(t *testing.T) {
	store := &fakeSubscriptionStore{}
	subscriptions, _ := subscriptionsWithLog(store)

	_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Type: domain.SubscriptionTypeParty})

	require.NoError(t, err)
	require.Len(t, store.addCalls, 1)
	assert.Equal(t, domain.SubscriptionTypeParty, store.addCalls[0].Type)
}

func TestSubscriptions_AddWithoutTypeIsSolo(t *testing.T) {
	store := &fakeSubscriptionStore{}
	subscriptions, _ := subscriptionsWithLog(store)

	_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}})

	require.NoError(t, err)
	require.Len(t, store.addCalls, 1)
	assert.Equal(t, domain.SubscriptionTypeSolo, store.addCalls[0].Type)
}

func TestSubscriptions_AddInvalidTypeAddsNothing(t *testing.T) {
	store := &fakeSubscriptionStore{listErr: errors.New("list must not run")}
	subscriptions, _ := subscriptionsWithLog(store)

	_, err := subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Type: "team"})

	require.ErrorIs(t, err, domain.ErrInvalidType)
	assert.Empty(t, store.addCalls)
}

func TestSubscriptions_ChangeType(t *testing.T) {
	testCases := []struct {
		name              string
		existing          []string
		change            domain.TypeChange
		wantNotSubscribed []string
		wantStoreChange   domain.TypeChange
		wantTypes         map[string]domain.SubscriptionType
	}{
		{
			name:            "every subscription",
			existing:        []string{"acme/api", "acme/web"},
			change:          domain.TypeChange{Type: domain.SubscriptionTypeParty},
			wantStoreChange: domain.TypeChange{Type: domain.SubscriptionTypeParty},
			wantTypes:       map[string]domain.SubscriptionType{"acme/api": domain.SubscriptionTypeParty, "acme/web": domain.SubscriptionTypeParty},
		},
		{
			name:            "named repository matches the stored lower case one",
			existing:        []string{"acme/api", "acme/web"},
			change:          domain.TypeChange{Repositories: []string{"Acme/API"}, Type: domain.SubscriptionTypeParty},
			wantStoreChange: domain.TypeChange{Repositories: []string{"acme/api"}, Type: domain.SubscriptionTypeParty},
			wantTypes:       map[string]domain.SubscriptionType{"acme/api": domain.SubscriptionTypeParty, "acme/web": domain.SubscriptionTypeSolo},
		},
		{
			name:            "all repositories subscription",
			existing:        []string{"acme/api", "*"},
			change:          domain.TypeChange{Repositories: []string{"*"}, Type: domain.SubscriptionTypeParty},
			wantStoreChange: domain.TypeChange{Repositories: []string{"*"}, Type: domain.SubscriptionTypeParty},
			wantTypes:       map[string]domain.SubscriptionType{"acme/api": domain.SubscriptionTypeSolo, "*": domain.SubscriptionTypeParty},
		},
		{
			name:              "not subscribed",
			existing:          []string{"acme/api", "acme/web"},
			change:            domain.TypeChange{Repositories: []string{"acme/api", "acme/ops", "ACME/Docs"}, Type: domain.SubscriptionTypeParty},
			wantNotSubscribed: []string{"acme/docs", "acme/ops"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &fakeSubscriptionStore{}
			store.seed(testCase.existing...)
			subscriptions, _ := subscriptionsWithLog(store)

			listed, err := subscriptions.ChangeType(t.Context(), subscriber, testCase.change)

			if testCase.wantNotSubscribed != nil {
				var notSubscribed *domain.NotSubscribedError
				require.ErrorAs(t, err, &notSubscribed)
				assert.Equal(t, testCase.wantNotSubscribed, notSubscribed.Repositories)
				assert.NotEmpty(t, notSubscribed.Error())
				assert.Empty(t, store.setTypeCalls, "nothing changes when a repository is not subscribed")
				return
			}
			require.NoError(t, err)
			require.Len(t, store.setTypeCalls, 1)
			assert.Equal(t, testCase.wantStoreChange, store.setTypeCalls[0])
			gotTypes := map[string]domain.SubscriptionType{}
			for _, subscription := range listed.Repositories {
				gotTypes[subscription.Repository] = subscription.Type
			}
			assert.Equal(t, testCase.wantTypes, gotTypes)
		})
	}
}

func TestSubscriptions_ChangeTypeRejects(t *testing.T) {
	testCases := []struct {
		name    string
		change  domain.TypeChange
		wantErr error
	}{
		{name: "empty type", change: domain.TypeChange{Type: ""}, wantErr: domain.ErrInvalidType},
		{name: "unknown type", change: domain.TypeChange{Type: "team"}, wantErr: domain.ErrInvalidType},
		{name: "empty repository list", change: domain.TypeChange{Repositories: []string{}, Type: domain.SubscriptionTypeParty}, wantErr: domain.ErrNoRepositories},
		{name: "only blank entries", change: domain.TypeChange{Repositories: []string{" "}, Type: domain.SubscriptionTypeParty}, wantErr: domain.ErrNoRepositories},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &fakeSubscriptionStore{listErr: errors.New("list must not run")}
			subscriptions, _ := subscriptionsWithLog(store)

			_, err := subscriptions.ChangeType(t.Context(), subscriber, testCase.change)

			require.ErrorIs(t, err, testCase.wantErr)
			assert.Empty(t, store.setTypeCalls)
		})
	}
}

func TestSubscriptions_ChangeTypeLogs(t *testing.T) {
	t.Run("rows changed", func(t *testing.T) {
		store := &fakeSubscriptionStore{}
		store.seed("acme/api", "acme/web")
		subscriptions, logs := subscriptionsWithLog(store)

		_, err := subscriptions.ChangeType(t.Context(), subscriber, domain.TypeChange{Type: domain.SubscriptionTypeParty})

		require.NoError(t, err)
		assert.Contains(t, logs.String(), "feed subscriptions changed")
		assert.Contains(t, logs.String(), "user=alice")
		assert.Contains(t, logs.String(), "token_id="+tokenID)
		assert.Contains(t, logs.String(), "type=party")
		assert.Contains(t, logs.String(), "count=2")
	})

	t.Run("no row changes", func(t *testing.T) {
		store := &fakeSubscriptionStore{}
		store.seed("acme/api")
		subscriptions, logs := subscriptionsWithLog(store)

		_, err := subscriptions.ChangeType(t.Context(), subscriber, domain.TypeChange{Type: domain.SubscriptionTypeSolo})

		require.NoError(t, err)
		assert.NotContains(t, logs.String(), "feed subscriptions changed")
	})
}

func TestSubscriptions_ChangeTypeStoreFailure(t *testing.T) {
	storeErr := errors.New("boom")
	store := &fakeSubscriptionStore{setTypeErr: storeErr}
	store.seed("acme/api")
	subscriptions, _ := subscriptionsWithLog(store)

	_, err := subscriptions.ChangeType(t.Context(), subscriber, domain.TypeChange{Type: domain.SubscriptionTypeParty})

	require.ErrorIs(t, err, storeErr)
}

var (
	followedCarol = domain.Author{ID: "557058:carol", Nickname: "carol-nick", Name: "Carol"}
	followedDave  = domain.Author{ID: "557058:dave", Nickname: "dave-nick", Name: "Dave"}
	namesakeOne   = domain.Author{ID: "557058:sam-one", Nickname: "sam", Name: "Sam One"}
	namesakeTwo   = domain.Author{ID: "557058:sam-two", Nickname: "sam", Name: "Sam Two"}
)

func authorIDsOf(subscriptions []domain.AuthorSubscription) []string {
	authorIDs := make([]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		authorIDs = append(authorIDs, subscription.AuthorID)
	}
	return authorIDs
}

func seedAuthorIDs(count int) []string {
	authorIDs := make([]string, 0, count)
	for index := range count {
		authorIDs = append(authorIDs, fmt.Sprintf("557058:stored-%d", index))
	}
	return authorIDs
}

func TestSubscriptions_AddAuthorsByNickname(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)
	fixture.directory.know("dave-nick", followedDave)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}})

	require.NoError(t, err)
	require.Len(t, fixture.authorStore.addCalls, 1)
	assert.Equal(t, domain.NewAuthorSubscriptions{TokenID: tokenID, AuthorIDs: []string{followedCarol.ID}, CreatedAt: now}, fixture.authorStore.addCalls[0])
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
	assert.Empty(t, fixture.repositories.addCalls, "an authors-only request writes no repository")
}

func TestSubscriptions_AddRepositoriesAndAuthorsTogether(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{
		Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}, Type: domain.SubscriptionTypeParty,
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api"}, repositoriesOf(listed.Repositories))
	assert.Equal(t, domain.SubscriptionTypeParty, listed.Repositories[0].Type)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
}

func TestSubscriptions_AddAuthorsOnlyIgnoresType(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.repositories.seed("acme/web")
	fixture.directory.know("carol-nick", followedCarol)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}, Type: domain.SubscriptionTypeParty})

	require.NoError(t, err)
	assert.Empty(t, fixture.repositories.addCalls)
	assert.Empty(t, fixture.repositories.setTypeCalls)
	require.Len(t, listed.Repositories, 1)
	assert.Equal(t, domain.SubscriptionTypeSolo, listed.Repositories[0].Type, "the type of an existing repository subscription stays")
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
}

func TestSubscriptions_AddAuthorsOnlyStillRejectsAnInvalidType(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}, Type: "team"})

	require.ErrorIs(t, err, domain.ErrInvalidType)
	assert.Empty(t, fixture.directory.resolveCalls, "the type is checked before any lookup")
	assert.Empty(t, fixture.authorStore.addCalls)
}

func TestSubscriptions_AddUnknownAuthorAddsNothing(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick", "bob"}})

	var unknown *domain.UnknownAuthorsError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, &domain.UnknownAuthorsError{Authors: []string{"bob"}}, unknown)
	assert.Contains(t, unknown.Error(), "unknown authors", "the text names the rule")
	assert.NotContains(t, unknown.Error(), "bob", "the text carries no typed value")
	assert.Empty(t, fixture.repositories.addCalls, "a rejected request writes no repository")
	assert.Empty(t, fixture.authorStore.addCalls, "a rejected request writes no author, also the known one")
}

func TestSubscriptions_AddUnknownAuthorsAreSorted(t *testing.T) {
	fixture := newSubscriptionsFixture()

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"zed", "bob", "mia"}})

	var unknown *domain.UnknownAuthorsError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, []string{"bob", "mia", "zed"}, unknown.Authors)
}

func TestSubscriptions_AddAmbiguousAuthorListsCandidates(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("sam", namesakeOne, namesakeTwo)
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"sam", "carol-nick"}})

	var ambiguous *domain.AmbiguousAuthorsError
	require.ErrorAs(t, err, &ambiguous)
	assert.Equal(t, []domain.AuthorMatch{{Query: "sam", Candidates: []domain.Author{namesakeOne, namesakeTwo}}}, ambiguous.Matches)
	assert.Contains(t, ambiguous.Error(), "ambiguous authors", "the text names the rule")
	assert.NotContains(t, ambiguous.Error(), "sam", "the text carries no typed value")
	assert.Empty(t, fixture.repositories.addCalls)
	assert.Empty(t, fixture.authorStore.addCalls)
}

func TestSubscriptions_AddAmbiguousAuthorsKeepRequestOrder(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("zoe", namesakeOne, namesakeTwo)
	fixture.directory.know("amy", namesakeOne, namesakeTwo)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"zoe", "amy"}})

	var ambiguous *domain.AmbiguousAuthorsError
	require.ErrorAs(t, err, &ambiguous)
	require.Len(t, ambiguous.Matches, 2)
	assert.Equal(t, []string{"zoe", "amy"}, []string{ambiguous.Matches[0].Query, ambiguous.Matches[1].Query})
}

func TestSubscriptions_AddUnknownWinsOverAmbiguous(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("sam", namesakeOne, namesakeTwo)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"sam", "bob"}})

	var unknown *domain.UnknownAuthorsError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t, []string{"bob"}, unknown.Authors)
	var ambiguous *domain.AmbiguousAuthorsError
	assert.NotErrorAs(t, err, &ambiguous)
}

func TestSubscriptions_AddWhenTheDirectoryIsUnavailableAddsNothing(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.resolveErr = domain.ErrAuthorDirectoryUnavailable

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}})

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable)
	var unknown *domain.UnknownAuthorsError
	assert.NotErrorAs(t, err, &unknown, "an unreadable directory is not an unknown author")
	assert.Empty(t, fixture.repositories.addCalls)
	assert.Empty(t, fixture.authorStore.addCalls)
}

func TestSubscriptions_AddWhenTheDirectoryFailsOtherwiseAddsNothing(t *testing.T) {
	fixture := newSubscriptionsFixture()
	directoryErr := errors.New("boom")
	fixture.directory.resolveErr = directoryErr

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}})

	require.ErrorIs(t, err, directoryErr)
	assert.NotContains(t, err.Error(), "carol-nick", "the error carries no typed value")
	assert.Empty(t, fixture.repositories.addCalls)
	assert.Empty(t, fixture.authorStore.addCalls)
}

func TestSubscriptions_AddUnverifiedStableIDIsStored(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.lookups = map[string]domain.AuthorLookup{
		"557058:zed": {Value: "557058:zed", Matches: []domain.Author{{ID: "557058:zed"}}, Verified: false},
	}

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"557058:zed"}})

	require.NoError(t, err)
	assert.Equal(t, []string{"557058:zed"}, authorIDsOf(listed.Authors))
}

func TestSubscriptions_AddTwoValuesForOneAuthorAddsOneRow(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)
	fixture.directory.know(followedCarol.ID, followedCarol)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick", followedCarol.ID}})

	require.NoError(t, err)
	require.Len(t, fixture.authorStore.addCalls, 1)
	assert.Equal(t, []string{followedCarol.ID}, fixture.authorStore.addCalls[0].AuthorIDs)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
	assert.Contains(t, fixture.logs.String(), "count=1")
}

func TestSubscriptions_AddAuthorsNormalizeTheTypedValues(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("Carol-Nick", followedCarol)
	fixture.directory.know("carol-nick", followedDave)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"  Carol-Nick ", "", "carol-nick", " "}})

	require.NoError(t, err)
	assert.Equal(t, []string{"Carol-Nick"}, fixture.directory.resolveCalls, "the first spelling is the only lookup")
	require.Len(t, fixture.authorStore.addCalls, 1)
	assert.Equal(t, []string{followedCarol.ID}, fixture.authorStore.addCalls[0].AuthorIDs)
}

func TestSubscriptions_AddAuthorCap(t *testing.T) {
	testCases := []struct {
		name          string
		storedAuthors int
		storedRepos   int
		requested     []string
		wantErr       bool
	}{
		{name: "199 stored and 2 new", storedAuthors: domain.MaxAuthorSubscriptionsPerToken - 1, requested: []string{"carol-nick", "dave-nick"}, wantErr: true},
		{name: "199 stored and 1 new", storedAuthors: domain.MaxAuthorSubscriptionsPerToken - 1, requested: []string{"carol-nick"}},
		{name: "199 stored, 1 new and 1 already stored", storedAuthors: domain.MaxAuthorSubscriptionsPerToken - 1, requested: []string{"carol-nick", "stored-0"}},
		{name: "199 stored and 1 new typed twice", storedAuthors: domain.MaxAuthorSubscriptionsPerToken - 1, requested: []string{"carol-nick", followedCarol.ID}},
		{name: "200 repository subscriptions do not count", storedRepos: domain.MaxSubscriptionsPerToken, requested: []string{"carol-nick"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newSubscriptionsFixture()
			fixture.authorStore.seed(tokenID, seedAuthorIDs(testCase.storedAuthors)...)
			for index := range testCase.storedRepos {
				fixture.repositories.seed(fmt.Sprintf("acme/stored-%d", index))
			}
			fixture.directory.know("carol-nick", followedCarol)
			fixture.directory.know(followedCarol.ID, followedCarol)
			fixture.directory.know("dave-nick", followedDave)
			fixture.directory.know("stored-0", domain.Author{ID: "557058:stored-0"})

			listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: testCase.requested})

			if testCase.wantErr {
				require.ErrorIs(t, err, domain.ErrTooManyAuthorSubscriptions)
				assert.EqualError(t, err, "feed: too many author subscriptions")
				assert.Empty(t, fixture.authorStore.addCalls)
				return
			}
			require.NoError(t, err)
			assert.LessOrEqual(t, len(listed.Authors), domain.MaxAuthorSubscriptionsPerToken)
			assert.Contains(t, authorIDsOf(listed.Authors), followedCarol.ID)
		})
	}
}

func TestSubscriptions_AddAuthorCapRejectsBeforeAnyWrite(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed(tokenID, seedAuthorIDs(domain.MaxAuthorSubscriptionsPerToken)...)
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}})

	require.ErrorIs(t, err, domain.ErrTooManyAuthorSubscriptions)
	assert.EqualError(t, err, "feed: too many author subscriptions")
	assert.Empty(t, fixture.repositories.addCalls, "the author cap rejects the request before the repository write")
}

func TestSubscriptions_AddRepositoryCapRejectsBeforeAnyWrite(t *testing.T) {
	fixture := newSubscriptionsFixture()
	for index := range domain.MaxSubscriptionsPerToken {
		fixture.repositories.seed(fmt.Sprintf("acme/stored-%d", index))
	}
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}})

	require.ErrorIs(t, err, domain.ErrTooManySubscriptions)
	assert.Empty(t, fixture.authorStore.addCalls, "the repository cap rejects the request before the author write")
}

func TestSubscriptions_AddEmptyRepositoriesAndAuthorsIsNoRepositories(t *testing.T) {
	fixture := newSubscriptionsFixture()

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{" "}, Authors: []string{""}})

	require.ErrorIs(t, err, domain.ErrNoRepositories)
	assert.Empty(t, fixture.directory.resolveCalls)
}

func TestSubscriptions_AddUnknownRepositoryDoesNotResolveAuthors(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/nope"}, Authors: []string{"carol-nick"}})

	var unknown *domain.UnknownRepositoriesError
	require.ErrorAs(t, err, &unknown)
	assert.Empty(t, fixture.directory.resolveCalls, "the repository check runs before the directory is asked")
	assert.Empty(t, fixture.authorStore.addCalls)
}

func TestSubscriptions_AddKeepsRepositoriesWhenTheAuthorWriteFails(t *testing.T) {
	fixture := newSubscriptionsFixture()
	writeErr := errors.New("boom")
	fixture.authorStore.addErr = writeErr
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"carol-nick"}})

	require.ErrorIs(t, err, writeErr)
	assert.Equal(t, []string{"acme/api"}, repositoriesOf(fixture.repositories.subscriptions), "the repository write comes first and stays")
	assert.NotContains(t, fixture.logs.String(), "feed author subscriptions added")
}

func TestSubscriptions_AddAlreadyFollowedAuthorWritesNothing(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed(tokenID, followedCarol.ID)
	fixture.directory.know("carol-nick", followedCarol)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}})

	require.NoError(t, err)
	assert.Empty(t, fixture.authorStore.addCalls)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
	assert.NotContains(t, fixture.logs.String(), "feed author subscriptions added")
}

func TestSubscriptions_AddOnlyReadsTheTokensOwnAuthors(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed(otherTokenID, seedAuthorIDs(domain.MaxAuthorSubscriptionsPerToken)...)
	fixture.directory.know("carol-nick", followedCarol)

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}})

	require.NoError(t, err)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors), "another token's authors neither count nor show")
}

func TestSubscriptions_AddAuthorsLogsIDsOnly(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"carol-nick"}})

	require.NoError(t, err)
	logged := fixture.logs.String()
	assert.Contains(t, logged, "feed author subscriptions added")
	assert.Contains(t, logged, "user=alice")
	assert.Contains(t, logged, "token_id="+tokenID)
	assert.Contains(t, logged, "count=1")
	assert.NotContains(t, logged, "carol-nick", "a typed value never reaches a log")
	assert.NotContains(t, logged, "Carol", "a name never reaches a log")
}

func TestSubscriptions_ListReturnsAuthors(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed(tokenID, followedCarol.ID)
	fixture.authorStore.seed("0123456789abcdef0123456789abcdef", followedDave.ID)

	listed, err := fixture.subscriptions.List(t.Context(), subscriber)

	require.NoError(t, err)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
}

func TestSubscriptions_ListWithoutAuthorsIsAnEmptyList(t *testing.T) {
	fixture := newSubscriptionsFixture()

	listed, err := fixture.subscriptions.List(t.Context(), subscriber)

	require.NoError(t, err)
	assert.NotNil(t, listed.Authors, "the response shows [] and not null")
	assert.Empty(t, listed.Authors)
}

func TestSubscriptions_ListAuthorStoreFailure(t *testing.T) {
	fixture := newSubscriptionsFixture()
	storeErr := errors.New("boom")
	fixture.authorStore.listErr = storeErr

	_, err := fixture.subscriptions.List(t.Context(), subscriber)

	require.ErrorIs(t, err, storeErr)
}

func TestSubscriptions_ChangeTypeReturnsAuthorsToo(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.repositories.seed("acme/api")
	fixture.authorStore.seed(tokenID, followedCarol.ID)

	listed, err := fixture.subscriptions.ChangeType(t.Context(), subscriber, domain.TypeChange{Type: domain.SubscriptionTypeParty})

	require.NoError(t, err)
	assert.Equal(t, domain.SubscriptionTypeParty, listed.Repositories[0].Type)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(listed.Authors))
}

func TestSubscriptions_RemoveAuthor(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed(tokenID, followedCarol.ID, followedDave.ID)

	err := fixture.subscriptions.RemoveAuthor(t.Context(), subscriber, 2)

	require.NoError(t, err)
	assert.Equal(t, []string{followedCarol.ID}, authorIDsOf(fixture.authorStore.subscriptions))
	logged := fixture.logs.String()
	assert.Contains(t, logged, "feed author subscription removed")
	assert.Contains(t, logged, "user=alice")
	assert.Contains(t, logged, "token_id="+tokenID)
	assert.Contains(t, logged, "author_id="+followedDave.ID)
}

func TestSubscriptions_RemoveAuthorOfAnotherTokenIsNotFound(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.authorStore.seed("0123456789abcdef0123456789abcdef", followedCarol.ID)

	err := fixture.subscriptions.RemoveAuthor(t.Context(), subscriber, 1)

	require.ErrorIs(t, err, domain.ErrSubscriptionNotFound)
	assert.Len(t, fixture.authorStore.subscriptions, 1, "another token's subscription stays")
	assert.NotContains(t, fixture.logs.String(), "feed author subscription removed")
}

func TestSubscriptions_RemoveAuthorIgnoresARepositorySubscriptionWithTheSameID(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.repositories.seed("acme/api")

	err := fixture.subscriptions.RemoveAuthor(t.Context(), subscriber, 1)

	require.ErrorIs(t, err, domain.ErrSubscriptionNotFound)
	assert.Len(t, fixture.repositories.subscriptions, 1)
}

type directoryBackedFixture struct {
	subscriptions *application.Subscriptions
	repositories  *fakeSubscriptionStore
	authorStore   *fakeAuthorSubscriptionStore
	source        *fakeAuthorSource
	logs          *bytes.Buffer
}

func newDirectoryBackedFixture(source *fakeAuthorSource) directoryBackedFixture {
	return newDirectoryBackedFixtureWithRequestTimeout(source, 0)
}

func newDirectoryBackedFixtureWithRequestTimeout(source *fakeAuthorSource, requestTimeout time.Duration) directoryBackedFixture {
	logger, logs := captureLogger()
	catalog := &fakeCatalog{repositories: []string{"acme/api"}}
	clock := &fakeClock{now: now}
	authorStore := &fakeAuthorSubscriptionStore{}
	repositories := &fakeSubscriptionStore{}
	directory := application.NewAuthorDirectory(domain.AuthorDirectoryParams{
		Source:   source,
		Catalog:  catalog,
		Clock:    clock,
		Settings: domain.AuthorDirectorySettings{CacheTTL: authorCacheTTL, RequestTimeout: requestTimeout},
		Logger:   logger,
	})
	subscriptions := application.NewSubscriptions(domain.SubscriptionsParams{
		Subscriptions:       repositories,
		AuthorSubscriptions: authorStore,
		Authors:             directory,
		Catalog:             catalog,
		Clock:               clock,
		Logger:              logger,
	})
	return directoryBackedFixture{subscriptions: subscriptions, repositories: repositories, authorStore: authorStore, source: source, logs: logs}
}

func TestSubscriptions_AddMoreThanFiftyAuthorsCallsNoHost(t *testing.T) {
	testCases := []struct {
		name          string
		typedCount    int
		wantErr       error
		wantHostCalls int
	}{
		{name: "fifty authors are resolved", typedCount: domain.MaxAuthorsPerRequest, wantHostCalls: domain.MaxAuthorsPerRequest},
		{name: "fifty-one authors are refused before any host call", typedCount: domain.MaxAuthorsPerRequest + 1, wantErr: domain.ErrTooManyAuthorSubscriptions},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			source := newFakeAuthorSource()
			typed := make([]string, 0, testCase.typedCount)
			for index := range testCase.typedCount {
				authorID := fmt.Sprintf("557058:typed-%d", index)
				source.users[authorID] = domain.Author{ID: authorID}
				typed = append(typed, authorID)
			}
			fixture := newDirectoryBackedFixture(source)

			_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: typed})

			require.ErrorIs(t, err, testCase.wantErr)
			if testCase.wantErr != nil {
				assert.EqualError(t, err, "feed: too many author subscriptions")
				assert.Empty(t, fixture.authorStore.addCalls)
			}
			assert.Len(t, source.findByIDCalls, testCase.wantHostCalls)
			assert.Empty(t, source.memberCalls)
		})
	}
}

func TestSubscriptions_AddLogsOneUnverifiedLineWithTheToken(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.notVerified("557058:zed")
	fixture.directory.notVerified("557058:yan")
	fixture.directory.know("carol-nick", followedCarol)

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"557058:zed", "carol-nick", "557058:yan"}})

	require.NoError(t, err)
	logged := fixture.logs.String()
	assert.Equal(t, 1, strings.Count(logged, "feed author not verified"))
	assert.Contains(t, logged, `level=INFO msg="feed author not verified" user=alice token_id=`+tokenID+` author_ids="[557058:zed 557058:yan]"`)
	assert.NotContains(t, logged, followedCarol.ID+"]", "a verified author is not listed")
}

func TestSubscriptions_AddLogsOnlyTheUnverifiedAuthorsItAdds(t *testing.T) {
	testCases := []struct {
		name        string
		typed       []string
		wantLogLine string
		wantNoLine  bool
	}{
		{name: "every unverified author is already followed", typed: []string{"557058:zed"}, wantNoLine: true},
		{name: "one followed and one new unverified author", typed: []string{"557058:zed", "557058:yan"}, wantLogLine: `author_ids=[557058:yan]`},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newSubscriptionsFixture()
			fixture.authorStore.seed(tokenID, "557058:zed")
			fixture.directory.notVerified("557058:zed")
			fixture.directory.notVerified("557058:yan")

			_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: testCase.typed})

			require.NoError(t, err)
			logged := fixture.logs.String()
			if testCase.wantNoLine {
				assert.NotContains(t, logged, "feed author not verified", "an author the token already follows is not a new unverified subscription")
				return
			}
			assert.Equal(t, 1, strings.Count(logged, "feed author not verified"))
			assert.Contains(t, logged, testCase.wantLogLine)
			assert.NotContains(t, logged, "557058:zed", "an author the token already follows is not logged")
		})
	}
}

func TestSubscriptions_AddRefusedRequestLogsNoUnverifiedLine(t *testing.T) {
	fixture := newSubscriptionsFixture()
	fixture.directory.notVerified("557058:zed")

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Authors: []string{"557058:zed", "nobody"}})

	var unknown *domain.UnknownAuthorsError
	require.ErrorAs(t, err, &unknown)
	assert.NotContains(t, fixture.logs.String(), "feed author not verified", "an ID that is not stored is not logged")
}

func TestSubscriptions_AddDeadlineDuringResolveWritesNothing(t *testing.T) {
	source := newFakeAuthorSource()
	source.findByIDWaits = true
	fixture := newDirectoryBackedFixture(source)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()

	_, err := fixture.subscriptions.Add(ctx, subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"557058:slow"}})

	require.ErrorIs(t, err, domain.ErrAuthorDirectoryUnavailable, "a deadline is never a host failure that keeps the ID unverified")
	assert.Empty(t, fixture.repositories.addCalls)
	assert.Empty(t, fixture.authorStore.addCalls)
	logs := fixture.logs.String()
	assert.NotContains(t, logs, "feed author not verified")
	assert.NotContains(t, logs, "feed author directory unavailable", "a deadline is not logged as a host failure")
}

func TestSubscriptions_AddWritesAfterTheAuthorDeadlinePasses(t *testing.T) {
	const requestTimeout = 20 * time.Millisecond
	source := newFakeAuthorSource()
	source.users["557058:alice"] = domain.Author{ID: "557058:alice"}
	fixture := newDirectoryBackedFixtureWithRequestTimeout(source, requestTimeout)
	fixture.repositories.addWait = 2 * requestTimeout
	fixture.authorStore.addWait = 2 * requestTimeout

	listed, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}, Authors: []string{"557058:alice"}})

	require.NoError(t, err, "the author deadline covers the directory only, not the writes")
	assert.Equal(t, []string{"acme/api"}, repositoriesOf(listed.Repositories))
	assert.Equal(t, []string{"557058:alice"}, authorIDsOf(listed.Authors))
	require.Len(t, source.findByIDDeadlines, 1)
	assert.WithinDuration(t, time.Now(), source.findByIDDeadlines[0], time.Second, "the directory lookup still runs under the author deadline")
}

func TestSubscriptions_AddRepositoriesOnlyLeavesTheAuthorsAlone(t *testing.T) {
	fixture := newSubscriptionsFixture()

	_, err := fixture.subscriptions.Add(t.Context(), subscriber, domain.SubscriptionRequest{Repositories: []string{"acme/api"}})

	require.NoError(t, err)
	assert.Zero(t, fixture.directory.resolveAllCalls, "a repository-only request asks no directory")
	assert.Empty(t, fixture.authorStore.addCalls)
	assert.NotContains(t, fixture.logs.String(), "feed author")
}
