package persistence_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/mptooling/notifycat/internal/platform/persistence"
)

func authoredPullRequest(repository string, number int, authorID string, updatedAt time.Time) persistence.FeedPullRequest {
	pullRequest := feedPullRequest(repository, number, updatedAt)
	pullRequest.AuthorID = authorID
	return pullRequest
}

func addAuthors(t *testing.T, db *gorm.DB, tokenID string, authorIDs ...string) int {
	t.Helper()
	added, err := persistence.NewFeedAuthorSubscriptions(db).Add(context.Background(), persistence.FeedAuthorSubscriptionBatch{
		TokenID: tokenID, AuthorIDs: authorIDs, CreatedAt: accessBaseTime,
	})
	require.NoError(t, err)
	return added
}

func listedAuthorIDs(t *testing.T, db *gorm.DB, tokenID string) []string {
	t.Helper()
	listed, err := persistence.NewFeedAuthorSubscriptions(db).List(context.Background(), tokenID)
	require.NoError(t, err)
	authorIDs := make([]string, 0, len(listed))
	for _, subscription := range listed {
		authorIDs = append(authorIDs, subscription.AuthorID)
	}
	return authorIDs
}

func authorClaim(tokenID string, authorIDs []string, repositories ...string) persistence.FeedAuthorClaim {
	return persistence.FeedAuthorClaim{TokenID: tokenID, AuthorIDs: authorIDs, Repositories: repositories, DeliveredAt: accessBaseTime}
}

type statementRecorder struct {
	mutex sync.Mutex
	verbs []string
}

func (r *statementRecorder) LogMode(logger.LogLevel) logger.Interface { return r }

func (r *statementRecorder) Info(context.Context, string, ...any) {}

func (r *statementRecorder) Warn(context.Context, string, ...any) {}

func (r *statementRecorder) Error(context.Context, string, ...any) {}

func (r *statementRecorder) Trace(_ context.Context, _ time.Time, statement func() (string, int64), _ error) {
	sql, _ := statement()
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.verbs = append(r.verbs, strings.Fields(sql)[0])
}

func (r *statementRecorder) recordedVerbs() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return append([]string{}, r.verbs...)
}

func recordStatements(db *gorm.DB) (*gorm.DB, *statementRecorder) {
	recorder := &statementRecorder{}
	return db.Session(&gorm.Session{Logger: recorder}), recorder
}

func TestFeedAuthorSubscriptions_AddKeepsExisting(t *testing.T) {
	db := newFeedDB(t)

	first := addAuthors(t, db, "t1", "a2", "a1")
	second := addAuthors(t, db, "t1", "a1", "a3")

	assert.Equal(t, 2, first)
	assert.Equal(t, 1, second, "only inserted rows count")
	assert.Equal(t, []string{"a2", "a1", "a3"}, listedAuthorIDs(t, db, "t1"), "listed in insert order, not by author id")
	assert.Empty(t, listedAuthorIDs(t, db, "t2"))
}

func TestFeedAuthorSubscriptions_AddRepeatedAuthorStoresOneRow(t *testing.T) {
	db := newFeedDB(t)

	added := addAuthors(t, db, "t1", "a1", "a1")

	assert.Equal(t, 1, added)
	assert.Equal(t, []string{"a1"}, listedAuthorIDs(t, db, "t1"))
}

func TestFeedAuthorSubscriptions_AddEmptyBatch(t *testing.T) {
	db := newFeedDB(t)
	recordedDB, recorder := recordStatements(db)

	added, err := persistence.NewFeedAuthorSubscriptions(recordedDB).Add(context.Background(), persistence.FeedAuthorSubscriptionBatch{TokenID: "t1"})

	require.NoError(t, err)
	assert.Zero(t, added)
	assert.Empty(t, recorder.recordedVerbs())
}

func TestFeedAuthorSubscriptions_DeleteOnlyOwn(t *testing.T) {
	db := newFeedDB(t)
	authors := persistence.NewFeedAuthorSubscriptions(db)
	ctx := context.Background()
	addAuthors(t, db, "t1", "a1")
	listed, err := authors.List(ctx, "t1")
	require.NoError(t, err)
	require.Len(t, listed, 1)

	_, foreignErr := authors.Delete(ctx, "t2", listed[0].ID)
	stillListed := listedAuthorIDs(t, db, "t1")
	deleted, ownErr := authors.Delete(ctx, "t1", listed[0].ID)

	require.ErrorIs(t, foreignErr, persistence.ErrNotFound)
	assert.Equal(t, []string{"a1"}, stillListed)
	require.NoError(t, ownErr)
	assert.Equal(t, listed[0], deleted)
	assert.Empty(t, listedAuthorIDs(t, db, "t1"))
}

func TestFeedAuthorSubscriptions_TokenDeleteCascades(t *testing.T) {
	db := newFeedDB(t)
	addAuthors(t, db, "t1", "a1", "a2")
	addAuthors(t, db, "t2", "a1")

	require.NoError(t, persistence.NewAccessTokens(db).Delete(context.Background(), "t1"))

	assert.Zero(t, countTable(t, db, "feed_author_subscriptions", "token_id = ?", "t1"))
	assert.EqualValues(t, 1, countTable(t, db, "feed_author_subscriptions", "token_id = ?", "t2"))
}

func TestFeedAuthorSubscriptions_RepositoryCleanupKeepsAuthorRows(t *testing.T) {
	db := newFeedDB(t)
	subscribe(t, db, "t1", "solo", "acme/api")
	addAuthors(t, db, "t1", "a1")
	addAuthors(t, db, "t2", "a2")

	removed, err := persistence.NewFeedSubscriptions(db).DeleteRepositories(context.Background(), []string{"acme/api"})

	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.EqualValues(t, 2, countTable(t, db, "feed_author_subscriptions", "1 = 1"))
}

func TestFeedDeliveries_ClaimAuthorsReturnsOnlyUndelivered(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	deliveries := persistence.NewFeedDeliveries(db)
	upsertAll(t, persistence.NewFeedPullRequests(db),
		authoredPullRequest("acme/api", 1, "a1", accessBaseTime),
		authoredPullRequest("acme/api", 2, "a2", accessBaseTime),
		authoredPullRequest("acme/api", 3, "a1", accessBaseTime),
	)
	seedDeliveries(t, db, persistence.FeedDelivery{TokenID: "t1", Repository: "acme/api", Number: 3, DeliveredAt: accessBaseTime})

	first, firstErr := deliveries.ClaimAuthors(ctx, authorClaim("t1", []string{"a1"}, "acme/api"))
	again, againErr := deliveries.ClaimAuthors(ctx, authorClaim("t1", []string{"a1"}, "acme/api"))

	require.NoError(t, firstErr)
	require.NoError(t, againErr)
	assert.Equal(t, []string{"acme/api#1"}, pullRequestLabels(first))
	assert.Empty(t, again)
	assert.NotNil(t, again)
}

func TestFeedDeliveries_ClaimAuthorsOfSeveralAuthors(t *testing.T) {
	db := newFeedDB(t)
	upsertAll(t, persistence.NewFeedPullRequests(db),
		authoredPullRequest("acme/api", 1, "a1", accessBaseTime),
		authoredPullRequest("acme/api", 2, "a2", accessBaseTime),
		authoredPullRequest("acme/api", 3, "a3", accessBaseTime),
	)

	claimed, err := persistence.NewFeedDeliveries(db).ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1", "a2"}, "acme/api"))

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api#1", "acme/api#2"}, pullRequestLabels(claimed))
}

func TestFeedDeliveries_ClaimAuthorsOrdersByUpdatedAtRepositoryAndNumber(t *testing.T) {
	db := newFeedDB(t)
	upsertAll(t, persistence.NewFeedPullRequests(db),
		authoredPullRequest("acme/api", 1, "a1", accessBaseTime.Add(2*time.Minute)),
		authoredPullRequest("acme/api", 2, "a1", accessBaseTime.Add(time.Minute)),
		authoredPullRequest("acme/web", 1, "a1", accessBaseTime),
		authoredPullRequest("acme/api", 3, "a1", accessBaseTime),
	)

	claimed, err := persistence.NewFeedDeliveries(db).ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1"}, "acme/api", "acme/web"))

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api#3", "acme/web#1", "acme/api#2", "acme/api#1"}, pullRequestLabels(claimed))
}

func TestFeedDeliveries_ClaimAuthorsLimitsToRepositories(t *testing.T) {
	db := newFeedDB(t)
	upsertAll(t, persistence.NewFeedPullRequests(db),
		authoredPullRequest("acme/api", 1, "a1", accessBaseTime),
		authoredPullRequest("acme/web", 2, "a1", accessBaseTime),
	)

	claimed, err := persistence.NewFeedDeliveries(db).ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1"}, "acme/api"))

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api#1"}, pullRequestLabels(claimed))
	assert.Zero(t, countTable(t, db, "feed_deliveries", "repository = ?", "acme/web"))
}

func TestFeedDeliveries_ClaimAuthorsSkipsARepositoryClaim(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	deliveries := persistence.NewFeedDeliveries(db)
	upsertAll(t, persistence.NewFeedPullRequests(db), authoredPullRequest("acme/api", 1, "a1", accessBaseTime))
	repositoryClaimed, repositoryErr := deliveries.Claim(ctx, persistence.FeedClaim{
		TokenID: "t1", Repositories: []string{"acme/api"}, DeliveredAt: accessBaseTime,
	})
	require.NoError(t, repositoryErr)
	require.Equal(t, []string{"acme/api#1"}, pullRequestLabels(repositoryClaimed))

	authorClaimed, err := deliveries.ClaimAuthors(ctx, authorClaim("t1", []string{"a1"}, "acme/api"))

	require.NoError(t, err)
	assert.Empty(t, authorClaimed)
	assert.EqualValues(t, 1, countTable(t, db, "feed_deliveries", "1 = 1"))
}

func TestFeedDeliveries_ClaimAuthorsStoresSoloDeliveries(t *testing.T) {
	db := newFeedDB(t)
	upsertAll(t, persistence.NewFeedPullRequests(db), authoredPullRequest("acme/api", 1, "a1", accessBaseTime))

	offset := time.FixedZone("plus2", 2*60*60)
	claim := authorClaim("t1", []string{"a1"}, "acme/api")
	claim.DeliveredAt = accessBaseTime.In(offset)

	_, err := persistence.NewFeedDeliveries(db).ClaimAuthors(context.Background(), claim)

	require.NoError(t, err)
	var stored []persistence.FeedDelivery
	require.NoError(t, db.Order("repository, number").Find(&stored).Error)
	assert.Equal(t, []string{"t1 acme/api#1 party=false"}, deliveryLabels(stored))
	assert.EqualValues(t, 1, countTable(t, db, "feed_deliveries", "delivered_at = ?", accessBaseTime), "an offset delivery time is stored in UTC")
}

func TestFeedDeliveries_ClaimAuthorsWritesFirstAndReadsOnlyWhatItInserted(t *testing.T) {
	db := newFeedDB(t)
	upsertAll(t, persistence.NewFeedPullRequests(db),
		authoredPullRequest("acme/api", 1, "a1", accessBaseTime),
		authoredPullRequest("acme/api", 2, "a2", accessBaseTime),
	)
	recordedDB, recorder := recordStatements(db)
	deliveries := persistence.NewFeedDeliveries(recordedDB)

	claimed, claimErr := deliveries.ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1"}, "acme/api"))
	claimStatements := recorder.recordedVerbs()
	_, nothingErr := deliveries.ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1"}, "acme/api"))
	allStatements := recorder.recordedVerbs()

	require.NoError(t, claimErr)
	require.NoError(t, nothingErr)
	assert.Equal(t, []string{"acme/api#1"}, pullRequestLabels(claimed))
	assert.Equal(t, []string{"INSERT", "SELECT"}, claimStatements, "the insert takes the write lock before any read")
	assert.Equal(t, []string{"INSERT"}, allStatements[len(claimStatements):], "no read when nothing was inserted")
}

func TestFeedDeliveries_ClaimAuthorsConcurrentCallersShareNothing(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	pullRequests := persistence.NewFeedPullRequests(db)
	deliveries := persistence.NewFeedDeliveries(db)
	for number := 1; number <= 20; number++ {
		upsertAll(t, pullRequests, authoredPullRequest("acme/api", number, "a1", accessBaseTime))
	}
	const callers = 8
	type outcome struct {
		claimed []persistence.FeedPullRequest
		err     error
	}
	outcomes := make([]outcome, callers)
	start := make(chan struct{})
	var group sync.WaitGroup
	for caller := range callers {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			claimed, err := deliveries.ClaimAuthors(ctx, authorClaim("t1", []string{"a1"}, "acme/api"))
			outcomes[caller] = outcome{claimed: claimed, err: err}
		}()
	}

	close(start)
	group.Wait()

	seen := map[string]bool{}
	for _, result := range outcomes {
		require.NoError(t, result.err)
		for _, item := range result.claimed {
			key := fmt.Sprintf("%s#%d", item.Repository, item.Number)
			assert.False(t, seen[key], "%s was delivered twice", key)
			seen[key] = true
		}
	}
	assert.Len(t, seen, 20)
}

func TestFeedDeliveries_ClaimAuthorsBeyondTheSQLiteVariableLimit(t *testing.T) {
	db := newFeedDB(t)
	const repositoryCount = 33_000
	require.NoError(t, db.Exec(`WITH RECURSIVE repository_numbers(number) AS (
			SELECT 1 UNION ALL SELECT number + 1 FROM repository_numbers WHERE number < ?)
		INSERT INTO feed_pull_requests (repository, number, author_id, head_sha, updated_at)
		SELECT 'acme/repo-' || number, 1, 'a1', 'sha-1', ? FROM repository_numbers`, repositoryCount, accessBaseTime).Error)
	repositories := make([]string, 0, repositoryCount)
	for number := 1; number <= repositoryCount; number++ {
		repositories = append(repositories, fmt.Sprintf("acme/repo-%d", number))
	}

	claimed, err := persistence.NewFeedDeliveries(db).ClaimAuthors(context.Background(), authorClaim("t1", []string{"a1"}, repositories...))

	require.NoError(t, err)
	assert.Len(t, claimed, repositoryCount)
	assert.EqualValues(t, repositoryCount, countTable(t, db, "feed_deliveries", "token_id = ?", "t1"))
}

func TestFeedDeliveries_ClaimAuthorsWithoutAuthorsOrRepositories(t *testing.T) {
	testCases := []struct {
		name         string
		authorIDs    []string
		repositories []string
	}{
		{name: "without authors", repositories: []string{"acme/api"}},
		{name: "without repositories", authorIDs: []string{"a1"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := newFeedDB(t)
			upsertAll(t, persistence.NewFeedPullRequests(db), authoredPullRequest("acme/api", 1, "a1", accessBaseTime))
			recordedDB, recorder := recordStatements(db)

			claimed, err := persistence.NewFeedDeliveries(recordedDB).ClaimAuthors(context.Background(),
				authorClaim("t1", testCase.authorIDs, testCase.repositories...))

			require.NoError(t, err)
			assert.NotNil(t, claimed)
			assert.Empty(t, claimed)
			assert.Empty(t, recorder.recordedVerbs(), "an empty list returns before any statement")
			assert.Zero(t, countTable(t, db, "feed_deliveries", "1 = 1"))
		})
	}
}

func TestFeedPullRequests_ChangedSinceByAuthors(t *testing.T) {
	db := newFeedDB(t)
	ctx := context.Background()
	pullRequests := persistence.NewFeedPullRequests(db)
	since := accessBaseTime
	before := since.Add(-time.Hour)
	upsertAll(t, pullRequests,
		authoredPullRequest("acme/api", 1, "a1", since),
		authoredPullRequest("acme/api", 2, "a1", before),
		authoredPullRequest("acme/api", 3, "a2", since),
		authoredPullRequest("acme/web", 4, "a1", since),
		authoredPullRequest("acme/api", 5, "a1", before),
		authoredPullRequest("acme/api", 6, "a1", before),
	)
	seedDeliveries(t, db,
		persistence.FeedDelivery{TokenID: "t1", Repository: "acme/api", Number: 2, DeliveredAt: since},
		persistence.FeedDelivery{TokenID: "t1", Repository: "acme/api", Number: 5, DeliveredAt: before},
		persistence.FeedDelivery{TokenID: "t2", Repository: "acme/api", Number: 6, DeliveredAt: since},
	)

	changed, err := pullRequests.ChangedSinceByAuthors(ctx, persistence.FeedAuthorSinceQuery{
		TokenID: "t1", AuthorIDs: []string{"a1"}, Repositories: []string{"acme/api"}, Since: since,
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api#2", "acme/api#1"}, pullRequestLabels(changed))
}

func TestFeedPullRequests_ChangedSinceByAuthorsWithoutAuthorsOrRepositories(t *testing.T) {
	testCases := []struct {
		name         string
		authorIDs    []string
		repositories []string
	}{
		{name: "without authors", repositories: []string{"acme/api"}},
		{name: "without repositories", authorIDs: []string{"a1"}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			db := newFeedDB(t)
			upsertAll(t, persistence.NewFeedPullRequests(db), authoredPullRequest("acme/api", 1, "a1", accessBaseTime))
			recordedDB, recorder := recordStatements(db)

			changed, err := persistence.NewFeedPullRequests(recordedDB).ChangedSinceByAuthors(context.Background(), persistence.FeedAuthorSinceQuery{
				TokenID: "t1", AuthorIDs: testCase.authorIDs, Repositories: testCase.repositories, Since: accessBaseTime,
			})

			require.NoError(t, err)
			assert.NotNil(t, changed)
			assert.Empty(t, changed)
			assert.Empty(t, recorder.recordedVerbs())
		})
	}
}

func TestMigration00013_DownDropsAuthorTableAndIndex(t *testing.T) {
	db := persistence.NewTestDB(t)
	ctx := context.Background()
	const countSQL = "SELECT count(*) FROM sqlite_master WHERE (type='table' AND name = 'feed_author_subscriptions') OR (type='index' AND name = 'feed_pull_requests_author')"
	var objectCount int

	require.NoError(t, persistence.MigrateDown(ctx, db))
	require.NoError(t, db.Raw(countSQL).Scan(&objectCount).Error)
	assert.Zero(t, objectCount)

	require.NoError(t, persistence.MigrateUp(ctx, db))
	require.NoError(t, db.Raw(countSQL).Scan(&objectCount).Error)
	assert.Equal(t, 2, objectCount)
}

func TestMigration00013_KeysTheAuthorLookup(t *testing.T) {
	db := persistence.NewTestDB(t)
	var planRows []struct{ Detail string }

	err := db.Raw(`EXPLAIN QUERY PLAN SELECT repository, number FROM feed_pull_requests
		WHERE author_id IN (SELECT value FROM json_each(?))
		AND repository IN (SELECT value FROM json_each(?))`, `["a1"]`, `["acme/api"]`).Scan(&planRows).Error

	require.NoError(t, err)
	planDetails := make([]string, 0, len(planRows))
	for _, row := range planRows {
		planDetails = append(planDetails, row.Detail)
	}
	assert.Contains(t, strings.Join(planDetails, "\n"), "feed_pull_requests_author")
}
