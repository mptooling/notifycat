package runtime_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"gorm.io/gorm"

	"github.com/mptooling/notifycat/internal/kernel"
	"github.com/mptooling/notifycat/internal/platform/config"
	"github.com/mptooling/notifycat/internal/platform/persistence"
	routingapp "github.com/mptooling/notifycat/internal/routing/application"
	routingdomain "github.com/mptooling/notifycat/internal/routing/domain"
)

const (
	bitbucketWorkspace     = "acme"
	bitbucketFakeEmail     = "bot@example.com"
	bitbucketFakeToken     = "bb-token"
	bitbucketFakeSecret    = "bb-webhook-secret"
	bitbucketMembersPath   = "/2.0/workspaces/acme/members"
	bitbucketUsersPath     = "/2.0/users/"
	bitbucketSecondPageKey = bitbucketMembersPath + "?page=2"
	bitbucketFirstPageKey  = bitbucketMembersPath + "?page=1"

	aliceAccountID   = "557058:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	firstAlexID      = "557058:bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	secondAlexID     = "557058:cccccccc-cccc-cccc-cccc-cccccccccccc"
	bobAccountID     = "557058:eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee"
	outsiderID       = "557058:dddddddd-dddd-dddd-dddd-dddddddddddd"
	outsiderUUID     = "{dddddddd-dddd-dddd-dddd-dddddddddddd}"
	unknownStableID  = "557058:ffffffff-ffff-ffff-ffff-ffffffffffff"
	userNotFound     = "User not found"
	aliceDisplayName = "Alice Doe"
)

type bitbucketFakeMember struct {
	accountID   string
	nickname    string
	displayName string
}

var (
	bitbucketMembersFirstPage = []bitbucketFakeMember{
		{accountID: aliceAccountID, nickname: "alice", displayName: aliceDisplayName},
		{accountID: firstAlexID, nickname: "alex", displayName: "Alex Roe"},
	}
	bitbucketMembersSecondPage = []bitbucketFakeMember{
		{accountID: secondAlexID, nickname: "alex", displayName: "Alex Poe"},
		{accountID: bobAccountID, nickname: "bob", displayName: "Bob Moe"},
	}
	bitbucketOutsider = bitbucketFakeMember{accountID: outsiderID, nickname: "outsider", displayName: "Olivia Out"}
)

type bitbucketMembersFake struct {
	*httptest.Server
	mutex    sync.Mutex
	requests map[string]int
}

func newBitbucketMembersFake(t *testing.T) *bitbucketMembersFake {
	t.Helper()

	fake := &bitbucketMembersFake{requests: map[string]int{}}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve(t)))
	t.Cleanup(fake.Close)
	return fake
}

func (fake *bitbucketMembersFake) requestCount(key string) int {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	return fake.requests[key]
}

func (fake *bitbucketMembersFake) totalRequests() int {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	total := 0
	for _, count := range fake.requests {
		total += count
	}
	return total
}

func (fake *bitbucketMembersFake) record(key string) {
	fake.mutex.Lock()
	defer fake.mutex.Unlock()
	fake.requests[key]++
}

func (fake *bitbucketMembersFake) serve(t *testing.T) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, request *http.Request) {
		if !assert.Equal(t, http.MethodGet, request.Method, "the author directory only reads: %s %s", request.Method, request.URL.Path) {
			http.Error(w, "the fake takes GET only", http.StatusBadRequest)
			return
		}
		email, token, hasBasic := request.BasicAuth()
		if !hasBasic || email != bitbucketFakeEmail || token != bitbucketFakeToken {
			fake.record(request.URL.Path + " unauthorized")
			writeBitbucketError(w, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		switch {
		case request.URL.Path == bitbucketMembersPath:
			fake.serveMembers(t, w, request)
		case strings.HasPrefix(request.URL.Path, bitbucketUsersPath):
			fake.serveUser(w, request)
		default:
			assert.Failf(t, "unexpected request to the Bitbucket fake", "%s %s", request.Method, request.URL.Path)
			http.Error(w, "unexpected path", http.StatusBadRequest)
		}
	}
}

func (fake *bitbucketMembersFake) serveMembers(t *testing.T, w http.ResponseWriter, request *http.Request) {
	assert.Equal(t, "100", request.URL.Query().Get("pagelen"), "the members list asks for the largest page")
	page := request.URL.Query().Get("page")
	if page == "" {
		page = "1"
	}
	fake.record(fmt.Sprintf("%s?page=%s", request.URL.Path, page))
	envelope := map[string]any{"size": 4, "pagelen": 100}
	switch page {
	case "1":
		next := url.URL{Path: bitbucketMembersPath, RawQuery: "page=2&pagelen=100"}
		envelope["page"] = 1
		envelope["next"] = fake.URL + next.String()
		envelope["values"] = workspaceMemberships(bitbucketMembersFirstPage)
	case "2":
		envelope["page"] = 2
		envelope["values"] = workspaceMemberships(bitbucketMembersSecondPage)
	default:
		assert.Failf(t, "unexpected members page", "page %q", page)
		http.Error(w, "unknown page", http.StatusBadRequest)
		return
	}
	writeBitbucketJSON(w, http.StatusOK, envelope)
}

func (fake *bitbucketMembersFake) serveUser(w http.ResponseWriter, request *http.Request) {
	selectedUser := strings.TrimPrefix(request.URL.Path, bitbucketUsersPath)
	fake.record(bitbucketUsersPath + selectedUser)
	if selectedUser != bitbucketOutsider.accountID && selectedUser != outsiderUUID {
		writeBitbucketError(w, http.StatusNotFound, userNotFound)
		return
	}
	writeBitbucketJSON(w, http.StatusOK, bitbucketUser(bitbucketOutsider))
}

func bitbucketUser(member bitbucketFakeMember) map[string]any {
	return map[string]any{
		"type":         "user",
		"account_id":   member.accountID,
		"uuid":         "{" + strings.TrimPrefix(member.accountID, "557058:") + "}",
		"nickname":     member.nickname,
		"display_name": member.displayName,
		"links":        map[string]any{"self": map[string]string{"href": "https://api.bitbucket.org/2.0/users/" + member.accountID}},
	}
}

func workspaceMemberships(members []bitbucketFakeMember) []map[string]any {
	memberships := make([]map[string]any, 0, len(members))
	for _, member := range members {
		memberships = append(memberships, map[string]any{
			"type":      "workspace_membership",
			"user":      bitbucketUser(member),
			"workspace": map[string]any{"type": "workspace", "slug": bitbucketWorkspace},
			"links":     map[string]any{},
		})
	}
	return memberships
}

func writeBitbucketJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeBitbucketError(w http.ResponseWriter, status int, message string) {
	writeBitbucketJSON(w, status, map[string]any{"type": "error", "error": map[string]string{"message": message}})
}

func bitbucketFeedConfig(t *testing.T, fake *bitbucketMembersFake) config.Config {
	t.Helper()

	cfg := agentAPIConfig(t)
	cfg.GitProvider = kernel.ProviderBitbucket
	cfg.BitbucketBaseURL = fake.URL + "/2.0"
	cfg.BitbucketToken = config.Secret(bitbucketFakeToken)
	cfg.BitbucketAuthEmail = bitbucketFakeEmail
	cfg.BitbucketWebhookSecret = config.Secret(bitbucketFakeSecret)
	cfg.SlackBaseURL = newSlackFake(t).URL
	cfg.AuthorCacheTTL = time.Hour
	cfg.Mappings = seedsToMappings(t, []mappingSeed{{repository: feedRepository, channel: "C123ABCDE"}})
	primeLock(t, cfg.ConfigFile, routingapp.NewProvider(
		routingdomain.Defaults{GitProvider: kernel.ProviderBitbucket}, cfg.Mappings, cfg.Digest))
	return cfg
}

func bitbucketPullRequestCreated(number int, accountID string) string {
	return fmt.Sprintf(`{
		"actor": {"type": "user", "display_name": %[1]q},
		"repository": {"full_name": %[2]q},
		"pullrequest": {
			"id": %[3]d, "title": "Retry failed deliveries", "description": "Adds a retry loop.", "state": "OPEN", "draft": false,
			"links": {"html": {"href": "https://bitbucket.org/acme/api/pull-requests/%[3]d"}},
			"author": {"type": "user", "display_name": %[1]q, "account_id": %[4]q},
			"source": {"commit": {"hash": %[5]q}, "branch": {"name": "feature/retries"}},
			"destination": {"branch": {"name": "main"}},
			"created_on": "2026-10-28T09:00:00.000000+00:00"
		}
	}`, aliceDisplayName, feedRepository, number, accountID, openedHeadSHA)
}

func deliverBitbucketPullRequest(t *testing.T, public *httptest.Server, payload string) int {
	t.Helper()

	status, _ := request(t, public, http.MethodPost, "/webhook/bitbucket", payload, map[string]string{
		"Content-Type":    "application/json",
		"X-Event-Key":     "pullrequest:created",
		"X-Hub-Signature": githubSignature(bitbucketFakeSecret, payload),
	})
	return status
}

type authorApp struct {
	public *httptest.Server
	admin  *httptest.Server
	fake   *bitbucketMembersFake
	cfg    config.Config
	clock  *movingClock
}

func startAuthorApp(t *testing.T, fake *bitbucketMembersFake, cfg config.Config, options ...fx.Option) *authorApp {
	t.Helper()

	clock := weekdayClock()
	public, adminServer := buildFeedApp(t, cfg, clock, options...)
	require.NotNil(t, adminServer)
	admin := httptest.NewServer(adminServer.Handler)
	t.Cleanup(admin.Close)
	return &authorApp{public: public, admin: admin, fake: fake, cfg: cfg, clock: clock}
}

func newAuthorApp(t *testing.T, options ...fx.Option) *authorApp {
	t.Helper()

	fake := newBitbucketMembersFake(t)
	return startAuthorApp(t, fake, bitbucketFeedConfig(t, fake), options...)
}

func (app *authorApp) newToken(t *testing.T, user string) map[string]string {
	t.Helper()

	adminAuth := map[string]string{"Authorization": "Bearer " + testAdminKey}
	return map[string]string{"Authorization": "Bearer " + redeemAgentToken(t, app.public, app.admin, adminAuth, user)}
}

func (app *authorApp) subscribe(t *testing.T, tokenAuth map[string]string, body string) (int, string) {
	t.Helper()

	return request(t, app.public, http.MethodPost, "/api/v1/subs", body, tokenAuth)
}

func (app *authorApp) deliverCreated(t *testing.T, number int, accountID string) {
	t.Helper()

	require.Equal(t, http.StatusOK, deliverBitbucketPullRequest(t, app.public, bitbucketPullRequestCreated(number, accountID)))
}

func (app *authorApp) poll(t *testing.T, tokenAuth map[string]string) []int {
	t.Helper()

	return pullRequestNumbers(listFeed(t, app.public, "", tokenAuth))
}

type authorSubscriptionsBody struct {
	Authors []struct {
		AuthorID string `json:"author_id"`
		Nickname string `json:"nickname"`
		Name     string `json:"name"`
	} `json:"authors"`
}

func decodeAuthorSubscriptions(t *testing.T, body string) authorSubscriptionsBody {
	t.Helper()

	var decoded authorSubscriptionsBody
	require.NoError(t, json.Unmarshal([]byte(body), &decoded))
	return decoded
}

func TestIntegration_FollowAnAuthorFlow(t *testing.T) {
	app := newAuthorApp(t)
	tokenAuth := app.newToken(t, "reviewer")

	listStatus, listBody := request(t, app.public, http.MethodGet, "/api/v1/authors?q=ali", "", tokenAuth)
	subscribeStatus, subscribeBody := app.subscribe(t, tokenAuth, `{"authors":["alice"]}`)
	require.Equal(t, http.StatusOK, subscribeStatus)
	app.deliverCreated(t, 7, aliceAccountID)
	firstPoll := app.poll(t, tokenAuth)
	secondPoll := app.poll(t, tokenAuth)

	assert.Equal(t, http.StatusOK, listStatus)
	assert.JSONEq(t, fmt.Sprintf(`{"authors":[{"id":%q,"nickname":"alice","name":%q}]}`, aliceAccountID, aliceDisplayName), listBody)
	subscribed := decodeAuthorSubscriptions(t, subscribeBody)
	require.Len(t, subscribed.Authors, 1)
	assert.Equal(t, aliceAccountID, subscribed.Authors[0].AuthorID)
	assert.Equal(t, "alice", subscribed.Authors[0].Nickname)
	assert.Equal(t, []int{7}, firstPoll)
	assert.Empty(t, secondPoll, "a pull request is delivered once per token")
	assert.Equal(t, 1, app.fake.requestCount(bitbucketFirstPageKey), "the member list is read once, then served from the cache")
	assert.Equal(t, 1, app.fake.requestCount(bitbucketSecondPageKey))
	assert.Zero(t, app.fake.requestCount(bitbucketUsersPath+aliceAccountID), "a nickname resolves from the member list, not from a user lookup")
}

func TestIntegration_RepositoryAndAuthorMatchComesOnce(t *testing.T) {
	app := newAuthorApp(t)
	tokenAuth := app.newToken(t, "reviewer")
	repositoryStatus, _ := app.subscribe(t, tokenAuth, `{"repositories":["acme/api"]}`)
	require.Equal(t, http.StatusOK, repositoryStatus)
	authorStatus, _ := app.subscribe(t, tokenAuth, `{"authors":["alice"]}`)
	require.Equal(t, http.StatusOK, authorStatus)
	app.deliverCreated(t, 7, aliceAccountID)

	firstPoll := app.poll(t, tokenAuth)
	secondPoll := app.poll(t, tokenAuth)

	assert.Equal(t, []int{7}, firstPoll, "a pull request that matches the repository and the author comes once")
	assert.Empty(t, secondPoll)
}

func TestIntegration_AmbiguousNicknameAcrossPages(t *testing.T) {
	app := newAuthorApp(t)
	tokenAuth := app.newToken(t, "reviewer")

	status, body := app.subscribe(t, tokenAuth, `{"authors":["alex"]}`)

	assert.Equal(t, http.StatusBadRequest, status)
	assert.JSONEq(t, fmt.Sprintf(`{"error":"ambiguous_author","matches":[{"query":"alex","candidates":[
		{"id":%q,"nickname":"alex","name":"Alex Roe"},
		{"id":%q,"nickname":"alex","name":"Alex Poe"}]}]}`, firstAlexID, secondAlexID), body,
		"one candidate comes from each page of the member list")
}

func TestIntegration_FollowAnOutsideContributorByID(t *testing.T) {
	app := newAuthorApp(t)
	tokenAuth := app.newToken(t, "reviewer")

	status, body := app.subscribe(t, tokenAuth, fmt.Sprintf(`{"authors":[%q]}`, outsiderID))
	require.Equal(t, http.StatusOK, status)
	app.deliverCreated(t, 7, outsiderID)
	delivered := app.poll(t, tokenAuth)

	subscribed := decodeAuthorSubscriptions(t, body)
	require.Len(t, subscribed.Authors, 1)
	assert.Equal(t, outsiderID, subscribed.Authors[0].AuthorID)
	assert.Equal(t, []int{7}, delivered)
	assert.Equal(t, 1, app.fake.requestCount(bitbucketUsersPath+outsiderID))
	assert.Zero(t, app.fake.requestCount(bitbucketFirstPageKey), "a stable ID never loads the member list")
}

func TestIntegration_FollowAnOutsideContributorByBracedUUID(t *testing.T) {
	app := newAuthorApp(t)
	tokenAuth := app.newToken(t, "reviewer")

	status, body := app.subscribe(t, tokenAuth, fmt.Sprintf(`{"authors":[%q]}`, outsiderUUID))
	require.Equal(t, http.StatusOK, status)
	app.deliverCreated(t, 7, outsiderID)
	delivered := app.poll(t, tokenAuth)

	subscribed := decodeAuthorSubscriptions(t, body)
	require.Len(t, subscribed.Authors, 1)
	assert.Equal(t, outsiderID, subscribed.Authors[0].AuthorID, "a {uuid} is stored as the account_id")
	assert.Equal(t, []int{7}, delivered)
	assert.Equal(t, 1, app.fake.requestCount(bitbucketUsersPath+outsiderUUID))
}

func TestIntegration_PartyMemberGetsAFollowedAuthorsPROnlyOnTheirTurn(t *testing.T) {
	app := newAuthorApp(t)
	followerAuth := app.newToken(t, "follower")
	takerAuth := app.newToken(t, "taker")
	for _, tokenAuth := range []map[string]string{followerAuth, takerAuth} {
		status, _ := app.subscribe(t, tokenAuth, `{"repositories":["acme/api"],"type":"party"}`)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, app.poll(t, tokenAuth))
	}
	followStatus, _ := app.subscribe(t, followerAuth, `{"authors":["alice"]}`)
	require.Equal(t, http.StatusOK, followStatus)
	sinceBeforeCreated := sinceQuery(app.clock)
	app.deliverCreated(t, 7, aliceAccountID)

	takerDelivered := app.poll(t, takerAuth)
	followerDelivered := app.poll(t, followerAuth)
	followerReceived := listFeed(t, app.public, sinceBeforeCreated, followerAuth)

	assert.Equal(t, []int{7}, takerDelivered)
	assert.Empty(t, followerDelivered, "the author target never claims a pull request of a party repository")
	assert.Empty(t, followerReceived, "a since read does not show a party pull request through the author target either")
}

func TestIntegration_NonMemberFollowerDoesNotChangeTheParty(t *testing.T) {
	app := newAuthorApp(t)
	followerAuth := app.newToken(t, "follower")
	firstMemberAuth := app.newToken(t, "first")
	secondMemberAuth := app.newToken(t, "second")
	for _, tokenAuth := range []map[string]string{firstMemberAuth, secondMemberAuth} {
		status, _ := app.subscribe(t, tokenAuth, `{"repositories":["acme/api"],"type":"party"}`)
		require.Equal(t, http.StatusOK, status)
		require.Empty(t, app.poll(t, tokenAuth))
	}
	followStatus, _ := app.subscribe(t, followerAuth, `{"authors":["alice"]}`)
	require.Equal(t, http.StatusOK, followStatus)
	app.deliverCreated(t, 7, aliceAccountID)

	followerDelivered := app.poll(t, followerAuth)
	firstDelivered := app.poll(t, firstMemberAuth)
	secondDelivered := app.poll(t, secondMemberAuth)

	assert.Equal(t, []int{7}, followerDelivered, "a follower with no party subscription gets the pull request")
	assert.Len(t, append(firstDelivered, secondDelivered...), 1, "the cap of one party review still gives it to exactly one member")
}

func TestIntegration_AuthorsWithoutATokenIs503(t *testing.T) {
	fake := newBitbucketMembersFake(t)
	cfg := bitbucketFeedConfig(t, fake)
	cfg.BitbucketToken = ""
	app := startAuthorApp(t, fake, cfg)
	tokenAuth := app.newToken(t, "reviewer")

	listStatus, listBody := request(t, app.public, http.MethodGet, "/api/v1/authors", "", tokenAuth)
	stableStatus, stableBody := app.subscribe(t, tokenAuth, fmt.Sprintf(`{"authors":[%q]}`, aliceAccountID))
	nicknameStatus, nicknameBody := app.subscribe(t, tokenAuth, `{"authors":["alice"]}`)

	assert.Equal(t, http.StatusServiceUnavailable, listStatus)
	assert.JSONEq(t, `{"error":"author_directory_unavailable"}`, listBody)
	assert.Equal(t, http.StatusOK, stableStatus, "a stable ID is stored unverified")
	stored := decodeAuthorSubscriptions(t, stableBody)
	require.Len(t, stored.Authors, 1)
	assert.Equal(t, aliceAccountID, stored.Authors[0].AuthorID)
	assert.Empty(t, stored.Authors[0].Nickname)
	assert.Equal(t, http.StatusServiceUnavailable, nicknameStatus)
	assert.JSONEq(t, `{"error":"author_directory_unavailable"}`, nicknameBody)
	assert.Zero(t, fake.totalRequests(), "without a token nothing goes to Bitbucket")
}

func TestIntegration_StartupCleanupKeepsAuthorSubscriptions(t *testing.T) {
	fake := newBitbucketMembersFake(t)
	cfg := bitbucketFeedConfig(t, fake)
	seedFeedSubscriptions(t, cfg, feedRepository, "acme/gone")
	seedAuthorSubscription(t, cfg, "token", aliceAccountID)
	var db *gorm.DB

	startAuthorApp(t, fake, cfg, fx.Populate(&db))

	var authorIDs []string
	require.NoError(t, db.Table("feed_author_subscriptions").Pluck("author_id", &authorIDs).Error)
	assert.Equal(t, []string{feedRepository}, storedFeedSubscriptions(t, db), "the unmapped repository subscription is removed")
	assert.Equal(t, []string{aliceAccountID}, authorIDs, "an author subscription belongs to no repository")
}

func seedAuthorSubscription(t *testing.T, cfg config.Config, tokenID, authorID string) {
	t.Helper()

	db, err := persistence.Open(cfg.DatabaseURL)
	require.NoError(t, err)
	defer func() {
		if sqlDB, closeErr := persistence.SQLDB(db); closeErr == nil {
			_ = sqlDB.Close()
		}
	}()
	added, err := persistence.NewFeedAuthorSubscriptions(db).Add(context.Background(), persistence.FeedAuthorSubscriptionBatch{
		TokenID: tokenID, AuthorIDs: []string{authorID}, CreatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.Equal(t, 1, added)
}

func TestIntegration_AuthorLogsHaveNoNames(t *testing.T) {
	logged := &lockedBuffer{}
	debugLogger := slog.New(slog.NewTextHandler(logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	app := newAuthorApp(t, fx.Replace(debugLogger))
	tokenAuth := app.newToken(t, "reviewer")
	listStatus, _ := request(t, app.public, http.MethodGet, "/api/v1/authors?q=ali", "", tokenAuth)
	ambiguousStatus, _ := app.subscribe(t, tokenAuth, `{"authors":["alex"]}`)
	unknownStatus, _ := app.subscribe(t, tokenAuth, `{"authors":["nobody"]}`)
	unknownIDStatus, _ := app.subscribe(t, tokenAuth, fmt.Sprintf(`{"authors":[%q]}`, unknownStableID))
	outsiderStatus, _ := app.subscribe(t, tokenAuth, fmt.Sprintf(`{"authors":[%q]}`, outsiderID))
	aliceStatus, _ := app.subscribe(t, tokenAuth, `{"authors":["alice"]}`)
	app.deliverCreated(t, 7, aliceAccountID)
	require.Equal(t, []int{7}, app.poll(t, tokenAuth))

	output := logged.String()

	assert.Equal(t, http.StatusOK, listStatus)
	assert.Equal(t, http.StatusBadRequest, ambiguousStatus)
	assert.Equal(t, http.StatusBadRequest, unknownStatus)
	assert.Equal(t, http.StatusBadRequest, unknownIDStatus)
	assert.Equal(t, http.StatusOK, outsiderStatus)
	assert.Equal(t, http.StatusOK, aliceStatus)
	assert.Equal(t, 1, app.fake.requestCount(bitbucketUsersPath+unknownStableID), "the unknown ID got its 404 from the fake")
	assert.Contains(t, output, "feed author subscriptions added", "the buffer captures the author logs")
	assert.Contains(t, output, "feed pull requests delivered")
	for _, secret := range []string{aliceDisplayName, "Alex Roe", "Olivia Out", "alice", "alex", "nobody", "outsider", userNotFound, bitbucketFakeEmail, bitbucketFakeToken} {
		assert.NotContains(t, output, secret, "a log line never carries a name, a nickname, a typed value, a response body, an email or a token")
	}
	assert.NotRegexp(t, `\bali\b`, output, "the list query never reaches a log")
}
