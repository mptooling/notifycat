# Author subscriptions, PR 1 (Bitbucket): implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An agent token can follow PR authors. Bitbucket workspace members are the author list. A PR reaches a token once, whatever number of its subscriptions match.

**Architecture:** The feed domain gets two new ports. `AuthorSource` reads people from the git host, with one adapter per host. `TargetFeed` claims PRs for one non-repository subscription target. A new use case, `application.AuthorDirectory`, holds the host-neutral rules: the in-memory cache, the partial-failure rule, and the resolve order. `application.AuthorFeed` is the first `TargetFeed`. `PullRequests.Next` runs it between the repository solo claim and the party claim, and passes the token's party repositories as excluded. The repository and party code paths do not change.

**Tech Stack:** Go 1.27.3, uber/fx value groups, GORM over SQLite with `json_each`, `golang.org/x/sync/singleflight` (already in `go.sum` as indirect), testify.

**Spec:** `docs/superpowers/specs/2026-11-25-author-subscriptions-design.md`. This plan is "Delivery" item 1. Docs are a separate stage (see "Inputs for the technical writer").

**Base:** branch `feat/feed-author-subscriptions` from `docs/author-subscriptions-spec` (`origin/main` `9d1a9ca` plus the spec and this plan). The plan names symbols, not line numbers.

## Global Constraints

- DDD + hexagonal + uber/fx per `CLAUDE.md`. Every use case and every infrastructure service has an interface in `feed/domain/interfaces.go`. Enums go in `enums.go`, constants in `constants.go`. More than 3 arguments (counting `ctx`) to an exported func or constructor → a DTO from the domain layer. Doc comments go on interfaces only.
- depguard: `feed/domain` imports only the kernel and the standard library. `feed/application` imports only `feed/domain` and the kernel (external modules such as `golang.org/x/sync` are allowed). `diagnostics/domain` and `diagnostics/application` import no infrastructure.
- Readable names (no `m`, `d`, `tc`). Table tests use `testCases` / `testCase`. testify, `(t, want, got)`, arrange / act / assert.
- Minimal comments. None that restate code.
- Conventional Commits. No `Co-Authored-By` trailer. No mention of AI. Never the literal string `BREAKING CHANGE`. PR title: `feat(feed): follow pull request authors (Bitbucket)`.
- Names from the spec: the new concept is **target** (`repository`, `author`). The existing `type` (`solo`, `party`) keeps its meaning. Author subscriptions have no `type`.
- Party rule (Pavlo): the author target never claims a PR of a repository where the token has a `party` subscription (directly or through `*` with type `party`). The party code does not change.
- Matching uses `feed_pull_requests.author_id` only. The database never stores an author name, nickname, or email.
- Logs carry author IDs only. No name, nickname, email, or typed value that did not resolve. No response body: an `*bitbucket.APIError` carries the body message, so log the reason and the status, never `err` from the members client.
- The directory only reads (`GET`). It never writes to the git host.
- Values: `MaxAuthorSubscriptionsPerToken = 200`. Members `pagelen=100`, page cap `MaxMemberPages = 50`. `agent_api.author_cache_ttl` default `1h`, range `1m` to `24h`, written in hours and minutes.
- SQL under the write lock (memory `notifycat-sqlite-write-lock`): a claim writes first, reads only the columns the response needs, and passes every list as one `json_each(?)` argument. No `IN ?` with a Go slice in new SQL.
- Tests follow memory `task-review-rubric-fakes-and-tests`: fakes use their key, a mutation check when RED was only a compile failure, error text names the value and the rule, each guard has its own case, one test per spec rule.
- **Task gate** (the "run the task gate" step in each task):

  ```bash
  go vet ./... && go test ./... && go test -race ./internal/feed/... ./internal/platform/... && go build ./...
  docker run --rm -v "$PWD":/app -w /app -v "$(go env GOMODCACHE)":/go/pkg/mod golangci/golangci-lint:v2.14.0 golangci-lint run ./...
  ```

  Expected: every command exits 0. `just` is not installed. Run `-count=20` only on one race test, never on a package.

## Review Focus

1. A Bitbucket `account_id` has two forms (`557058:<uuid>` and 24 hex characters), and a `{uuid}` is not an `account_id`. A `{uuid}` must never be stored as `author_id`, or the subscription never matches (Task 5, `TestBitbucketAuthorSource_IDForm`; Task 6, `TestAuthorDirectory_ResolveAliasStoresTheAccountID`).
2. An email with a quote or a bracket goes into the Bitbucket `q` filter. It must be refused before the call, so it cannot change the query (Task 3, `TestFindWorkspaceMembersByEmail_RefusesQueryCharacters`).
3. Two typed values that resolve to the same person (`alice` and her `account_id`) must make one row and count once against the cap (Task 8, `TestSubscriptions_AddTwoValuesForOneAuthorAddsOneRow`).
4. The member list is cut by the page cap. A nickname that is not found then must give `503`, not `unknown_author` (Task 6, `TestAuthorDirectory_ResolveNotFoundInATruncatedListIsUnavailable`).
5. A body with only `authors` and `"type":"party"` must not fail, and must not change any repository subscription (Task 8, `TestSubscriptions_AddAuthorsOnlyIgnoresType`).

## File structure

| File | Change | Holds |
| --- | --- | --- |
| `internal/platform/config/config.go`, `config_test.go` | modify | `AuthorCacheTTL` |
| `internal/routing/domain/party.go`, `constants.go`, `party_test.go` | modify | `ParseAuthorCacheTTL` and its limits |
| `internal/platform/persistence/migrations/00013_feed_author_subscriptions.sql` | create | table and index |
| `internal/platform/persistence/models.go` | modify | `FeedAuthorSubscription`, `FeedAuthorSubscriptionBatch`, `FeedAuthorClaim`, `FeedAuthorSinceQuery` |
| `internal/platform/persistence/feed_authors.go`, `feed_authors_test.go` | create | author subscription repo, `ClaimAuthors`, `ChangedSinceByAuthors` |
| `internal/platform/bitbucket/members.go`, `members_test.go` | create | `ListWorkspaceMembers`, `GetUser`, `FindWorkspaceMembersByEmail` |
| `internal/feed/domain/{enums,constants,models,errors,interfaces}.go` | modify | contracts of this plan |
| `internal/feed/infrastructure/author_subscription_repo.go` | create | `AuthorSubscriptionStore` adapter |
| `internal/feed/infrastructure/delivery_repo.go`, `pull_request_repo.go` | modify | `ClaimAuthors`, `ChangedSinceByAuthors` adapters |
| `internal/feed/infrastructure/bitbucket_author_source.go`, `github_author_source.go` (+ tests) | create | `AuthorSource` adapters |
| `internal/feed/application/author_directory.go` (+ test) | create | cache, resolve rules |
| `internal/feed/application/author_feed.go` (+ test) | create | `TargetFeed` for authors |
| `internal/feed/application/pull_requests.go`, `subscriptions.go`, `fakes_test.go` (+ tests) | modify | target wiring, author subscribe |
| `internal/feed/infrastructure/authors_handler.go`, `subs_handler.go`, `routes.go` (+ tests) | create/modify | HTTP |
| `internal/feed/module.go`, `module_test.go` | modify | fx wiring |
| `internal/runtime/module.go`, `feed.go` | modify | author source and settings providers |
| `internal/diagnostics/{domain,application,infrastructure}`, `cmd/notifycat-doctor/main.go` | modify/create | "author directory" check |
| `internal/runtime/integration_authors_test.go` | create | end-to-end flow with a Bitbucket fake |

---

### Task 1: Cache setting `agent_api.author_cache_ttl` (sonnet)

**Files:**
- Modify: `internal/routing/domain/constants.go`, `internal/routing/domain/party.go`, `internal/routing/domain/party_test.go`
- Modify: `internal/platform/config/config.go`, `internal/platform/config/config_test.go`, `config.example.yaml`

**Interfaces:**
- Produces: `routingdomain.ParseAuthorCacheTTL(value string) (time.Duration, error)`. Constants `DefaultAuthorCacheTTL = time.Hour`, `MinAuthorCacheTTL = time.Minute`, `MaxAuthorCacheTTL = 24 * time.Hour`, `AuthorCacheTTLRangeText = "1m to 24h"`. `config.Config.AuthorCacheTTL time.Duration`. File key `agent_api.author_cache_ttl` (string).

- [ ] **Step 1: Write the failing tests.**
  - `TestParseAuthorCacheTTL` (table): `"1m"` → 1m, `"30m"` → 30m, `"1h"` → 1h, `"1h30m"` → 90m, `"24h"` → 24h. Errors: `""`, `"59s"`, `"30s"`, `"0m"`, `"25h"`, `"1.5h"`, `"1d"`. Each error text contains the value and `1m to 24h`.
  - `TestLoad_AuthorCacheTTLDefaultsToOneHour`: no key → `cfg.AuthorCacheTTL == time.Hour`.
  - `TestLoad_AuthorCacheTTLFromFile`: `agent_api: {author_cache_ttl: 15m}` → 15m.
  - `TestLoad_AuthorCacheTTLOutOfRangeFailsStartup`: `25h` → error that contains `agent_api.author_cache_ttl`.
- [ ] **Step 2: Run** `go test ./internal/routing/domain/ ./internal/platform/config/ -run 'AuthorCacheTTL'`. Expected: FAIL (undefined symbols).
- [ ] **Step 3: Implement.** Reuse the hours-and-minutes format check of `ParsePartyDeadline` (seconds are refused). Parse the key in `applyPartySettings`' neighbor `applyAuthorCacheTTL(&cfg, fs)`. Add the key with its default to `config.example.yaml` under `agent_api`.
- [ ] **Step 4: Run the task gate.** Expected: PASS.
- [ ] **Step 5: Commit** `feat(config): agent_api.author_cache_ttl`.

### Task 2: Author subscription table, author claim and author since (opus)

**Files:**
- Create: `internal/platform/persistence/migrations/00013_feed_author_subscriptions.sql`
- Modify: `internal/platform/persistence/models.go`
- Create: `internal/platform/persistence/feed_authors.go`, `internal/platform/persistence/feed_authors_test.go`

**Interfaces:**
- Produces (package `persistence`):
  - `FeedAuthorSubscription{ID int64; TokenID, AuthorID string; CreatedAt time.Time}`, table `feed_author_subscriptions`.
  - `FeedAuthorSubscriptionBatch{TokenID string; AuthorIDs []string; CreatedAt time.Time}`.
  - `FeedAuthorClaim{TokenID string; AuthorIDs, Repositories []string; DeliveredAt time.Time}`.
  - `FeedAuthorSinceQuery{TokenID string; AuthorIDs, Repositories []string; Since time.Time}`.
  - `NewFeedAuthorSubscriptions(db *gorm.DB) *FeedAuthorSubscriptions` with `List(ctx, tokenID) ([]FeedAuthorSubscription, error)` ordered by `id`, `Add(ctx, FeedAuthorSubscriptionBatch) (int, error)` (inserted rows only, `ON CONFLICT DO NOTHING`), `Delete(ctx, tokenID string, id int64) (FeedAuthorSubscription, error)` (`ErrNotFound` when not the token's).
  - `(*FeedDeliveries).ClaimAuthors(ctx, FeedAuthorClaim) ([]FeedPullRequest, error)`.
  - `(*FeedPullRequests).ChangedSinceByAuthors(ctx, FeedAuthorSinceQuery) ([]FeedPullRequest, error)`.

Migration body (exact):

```sql
-- +goose Up
CREATE TABLE feed_author_subscriptions (
    id         INTEGER  PRIMARY KEY,
    token_id   TEXT     NOT NULL REFERENCES access_tokens(id) ON DELETE CASCADE,
    author_id  TEXT     NOT NULL,
    created_at DATETIME NOT NULL,
    UNIQUE (token_id, author_id)
);
CREATE INDEX feed_pull_requests_author ON feed_pull_requests(author_id);

-- +goose Down
DROP INDEX feed_pull_requests_author;
DROP TABLE feed_author_subscriptions;
```

`ClaimAuthors` SQL rule: one transaction. The first statement is the insert, so SQLite takes the write lock before any read:

```sql
INSERT INTO feed_deliveries (token_id, repository, number, delivered_at)
SELECT ?, repository, number, ? FROM feed_pull_requests
WHERE author_id IN (SELECT value FROM json_each(?))
  AND repository IN (SELECT value FROM json_each(?))
ON CONFLICT DO NOTHING RETURNING repository, number
```

Then read the inserted keys through `keysFromJSONSQL` (one JSON argument), ordered `updated_at, repository, number`. Return early, with no read, when the insert returned no row, and when `AuthorIDs` or `Repositories` is empty. The `party` column keeps its default `0`. `ChangedSinceByAuthors` is `ChangedSince` with the same two `json_each` filters.

- [ ] **Step 1: Write the failing tests** in `feed_authors_test.go` (use `newFeedDB(t)` and the seed helpers of `feed_test.go`):
  - `TestFeedAuthorSubscriptions_AddKeepsExisting`: add `["a1","a2"]`, then `["a2","a3"]` → second call returns `1`. `List` gives `a1, a2, a3` in `id` order.
  - `TestFeedAuthorSubscriptions_DeleteOnlyOwn`: a delete with another token's id gives `ErrNotFound`, and the row stays.
  - `TestFeedAuthorSubscriptions_TokenDeleteCascades`: delete the `access_tokens` row → no author row is left.
  - `TestFeedAuthorSubscriptions_RepositoryCleanupKeepsAuthorRows`: `NewFeedSubscriptions(db).DeleteRepositories(ctx, ["acme/api"])` leaves every `feed_author_subscriptions` row.
  - `TestFeedDeliveries_ClaimAuthorsReturnsOnlyUndelivered`: PRs `acme/api#1` (author `a1`), `#2` (author `a2`), `#3` (author `a1`, already delivered to `t1`). Claim `t1`, authors `["a1"]`, repositories `["acme/api"]` → `[acme/api#1]`. A second claim → empty.
  - `TestFeedDeliveries_ClaimAuthorsLimitsToRepositories`: an `a1` PR in `acme/web` is not claimed when `Repositories` is `["acme/api"]`.
  - `TestFeedDeliveries_ClaimAuthorsSkipsARepositoryClaim`: `Claim` (repository) delivers `acme/api#1` first, then `ClaimAuthors` for its author returns nothing. One `feed_deliveries` row exists.
  - `TestFeedDeliveries_ClaimAuthorsStoresSoloDeliveries`: the inserted row has `party = false`.
  - `TestFeedDeliveries_ClaimAuthorsConcurrentCallersShareNothing`: copy of `TestFeedDeliveries_ClaimConcurrentCallersShareNothing` for one token and 8 goroutines → the union has each PR once.
  - `TestFeedDeliveries_ClaimAuthorsBeyondTheSQLiteVariableLimit`: seed 33,000 repositories with one `a1` PR each (recursive CTE, like `TestFeedDeliveries_ClaimPartyBeyondTheSQLiteVariableLimit`). Claim with all 33,000 repositories → 33,000 PRs, no error.
  - `TestFeedDeliveries_ClaimAuthorsWithoutAuthorsOrRepositories`: both empty cases return an empty slice and write no row.
  - `TestFeedPullRequests_ChangedSinceByAuthors`: returns an `a1` PR updated at or after `since`, and an older `a1` PR delivered to the token at or after `since`. It skips another author, another repository, and an older PR not delivered after `since`.
  - `TestMigration00013_DownDropsAuthorTableAndIndex`: after the down step, neither `feed_author_subscriptions` nor `feed_pull_requests_author` exists.
  - `TestMigration00013_KeysTheAuthorLookup`: `EXPLAIN QUERY PLAN` of the author filter uses `feed_pull_requests_author`.
- [ ] **Step 2: Run** `go test ./internal/platform/persistence/ -run 'FeedAuthor|ClaimAuthors|ChangedSinceByAuthors|Migration00013'`. Expected: FAIL.
- [ ] **Step 3: Implement** the migration, the models, and the three repo methods above.
- [ ] **Step 4: Run** the same command, then `go test -race -count=20 ./internal/platform/persistence/ -run TestFeedDeliveries_ClaimAuthorsConcurrentCallersShareNothing`. Expected: PASS.
- [ ] **Step 5: Run the task gate**, then commit `feat(persistence): feed author subscriptions and author claim`.

### Task 3: Bitbucket members client (sonnet)

**Files:**
- Create: `internal/platform/bitbucket/members.go`, `internal/platform/bitbucket/members_test.go`

**Interfaces:**
- Produces (package `bitbucket`):
  - `Member{AccountID, UUID, Nickname, DisplayName string}` (JSON from `values[].user`: `account_id`, `uuid`, `nickname`, `display_name`).
  - `WorkspaceMembers{Members []Member; Truncated bool}`.
  - `const MemberPageLen = 100`, `const MaxMemberPages = 50`.
  - `(*Client).ListWorkspaceMembers(ctx, workspace string) (WorkspaceMembers, error)`: `GET /workspaces/{workspace}/members?pagelen=100`, follows `next` through `getPaginated`, stops after `MaxMemberPages` pages with `Truncated: true`.
  - `(*Client).GetUser(ctx, selectedUser string) (Member, error)`: `GET /users/{selectedUser}` with `url.PathEscape`. The value is an `account_id` or a `{uuid}`.
  - `(*Client).FindWorkspaceMembersByEmail(ctx, workspace, email string) ([]Member, error)`: `GET /workspaces/{workspace}/members?q=user.email IN ("<email>")`, URL-escaped through `url.Values`.
  - `var ErrInvalidEmail = errors.New("bitbucket: email has a character the members filter cannot take")`.
  - Non-2xx stays a typed `*APIError` (status `401`, `403`, `404`, and so on).

- [ ] **Step 1: Write the failing tests** with `httptest` (inside handlers use `assert`):
  - `TestListWorkspaceMembers_FollowsNext`: page 1 has one member and an absolute `next`. Page 2 has one member. Result has both, `Truncated == false`. The first request has `pagelen=100`.
  - `TestListWorkspaceMembers_StopsAtThePageCap`: the server always returns a `next`. The client makes exactly 50 requests, and `Truncated == true`.
  - `TestListWorkspaceMembers_BasicAuth`: with an email, the request has Basic `email:token`.
  - `TestListWorkspaceMembers_ForbiddenIsAPIError`: `403` → `*APIError` with `Status == 403`. The error text has no token.
  - `TestGetUser_EscapesTheBracedUUID`: `{6a1b…}` reaches the server as the escaped path segment, and the decoded `Member` has all four fields.
  - `TestGetUser_NotFoundIsAPIError`: `404` → `Status == 404`.
  - `TestFindWorkspaceMembersByEmail_SendsTheFilter`: the server sees `q` equal to `user.email IN ("alice@example.com")`.
  - `TestFindWorkspaceMembersByEmail_RefusesQueryCharacters` (table: `a"b@x.y`, `a)b@x.y`, `a\b@x.y`, `a b@x.y`): `ErrInvalidEmail`, and the server gets no request.
- [ ] **Step 2: Run** `go test ./internal/platform/bitbucket/ -run 'Members|GetUser'`. Expected: FAIL.
- [ ] **Step 3: Implement** the three methods.
- [ ] **Step 4: Run the task gate.** Expected: PASS.
- [ ] **Step 5: Commit** `feat(bitbucket): read workspace members and users`.

### Task 4: Feed contracts and store adapters (sonnet)

**Files:**
- Modify: `internal/feed/domain/enums.go`, `constants.go`, `models.go`, `errors.go`, `interfaces.go`
- Create: `internal/feed/infrastructure/author_subscription_repo.go`, `internal/feed/infrastructure/author_repos_test.go`
- Modify: `internal/feed/infrastructure/delivery_repo.go`, `internal/feed/infrastructure/pull_request_repo.go`

**Interfaces (all in `feed/domain`):**
- `enums.go`:
  - `type SubscriptionTarget string` with `SubscriptionTargetRepository = "repository"`, `SubscriptionTargetAuthor = "author"`.
  - `type AuthorSourceFailure string` with `no_token`, `unauthorized`, `forbidden`, `not_found`, `request_failed`, `not_supported`.
  - `type AuthorIDForm int` with `AuthorIDFormNone`, `AuthorIDFormStable` (store as is), `AuthorIDFormAlias` (look up first, for example a Bitbucket `{uuid}`).
  - `ErrorCode`: `ErrorCodeUnknownAuthor = "unknown_author"`, `ErrorCodeAmbiguousAuthor = "ambiguous_author"`, `ErrorCodeAuthorDirectoryUnavailable = "author_directory_unavailable"`.
- `constants.go`: `MaxAuthorSubscriptionsPerToken = 200`, `AuthorsPattern = "GET /api/v1/authors"`, `RemoveAuthorSubscriptionPattern = "DELETE /api/v1/subs/authors/{id}"`, `AuthorQueryParameter = "q"`, `EmailSeparator = "@"`.
- `models.go`:
  - `Author{ID, Nickname, Name string}`, `OrganizationMembers{Authors []Author; Truncated bool}`.
  - `AuthorSubscription{ID int64; TokenID, AuthorID string; CreatedAt time.Time}`, `NewAuthorSubscriptions{TokenID string; AuthorIDs []string; CreatedAt time.Time}`.
  - `SubscriptionList{Repositories []Subscription; Authors []AuthorSubscription}`.
  - `SubscriptionRequest` gains `Authors []string`.
  - `AuthorLookup{Value string; Matches []Author; Verified bool}`. Zero matches = unknown, one = found, more = ambiguous. `Verified == false` only for a stable ID stored without a check.
  - `AuthorMatch{Query string; Candidates []Author}`.
  - `TargetClaim{TokenID string; DeliveredAt time.Time; ExcludedRepositories []string}`, `TargetSinceQuery{TokenID string; Since time.Time; ExcludedRepositories []string}`.
  - `AuthorClaim{TokenID string; AuthorIDs, Repositories []string; DeliveredAt time.Time}`, `AuthorSinceQuery{TokenID string; AuthorIDs, Repositories []string; Since time.Time}`.
  - `AuthorDirectorySettings{CacheTTL time.Duration}`.
  - `AuthorDirectoryParams{Source AuthorSource; Catalog RepositoryCatalog; Clock Clock; Settings AuthorDirectorySettings; Logger *slog.Logger}`.
  - `AuthorFeedParams{AuthorSubscriptions AuthorSubscriptionStore; PullRequests PullRequestStore; Deliveries DeliveryStore; Catalog RepositoryCatalog}`.
  - `SubscriptionsParams` gains `AuthorSubscriptions AuthorSubscriptionStore` and `Authors AuthorDirectory`. `PullRequestsParams` gains `Targets []TargetFeed`.
  - `RoutesParams{Subscriptions Subscriptions; PullRequests PullRequests; Authors AuthorDirectory; Logger *slog.Logger}`.
- `errors.go`:
  - `ErrAuthorDirectoryUnavailable = errors.New("feed: author directory unavailable")`, `ErrTooManyAuthorSubscriptions = errors.New("feed: too many author subscriptions")`.
  - `UnknownAuthorsError{Authors []string}`, `AmbiguousAuthorsError{Matches []AuthorMatch}`.
  - `AuthorSourceError{Organization string; Reason AuthorSourceFailure; Status int}`. `Error()` gives `feed: author source <organization>: <reason> (<status>)`, with no body.
- `interfaces.go` (doc comments as in the spec):
  - `AuthorSource { Members(ctx, organization string) (OrganizationMembers, error); FindByID(ctx, id string) (Author, bool, error); FindByEmail(ctx, organization, email string) ([]Author, error); IDForm(value string) AuthorIDForm }`.
  - `AuthorDirectory { List(ctx, query string) ([]Author, error); Resolve(ctx, value string) (AuthorLookup, error); Cached(ids []string) map[string]Author }`.
  - `AuthorSubscriptionStore { List(ctx, tokenID) ([]AuthorSubscription, error); Add(ctx, NewAuthorSubscriptions) (int, error); Delete(ctx, tokenID string, id int64) (AuthorSubscription, error) }`.
  - `TargetFeed { Target() SubscriptionTarget; Claim(ctx, TargetClaim) ([]PullRequest, error); Since(ctx, TargetSinceQuery) ([]PullRequest, error) }`.
  - `DeliveryStore` gains `ClaimAuthors(ctx, AuthorClaim) ([]PullRequest, error)`. `PullRequestStore` gains `ChangedSinceByAuthors(ctx, AuthorSinceQuery) ([]PullRequest, error)`.
  - `Subscriptions`: `List`, `Add`, and `ChangeType` return `SubscriptionList`. New `RemoveAuthor(ctx, subscriber, id int64) error` (`ErrSubscriptionNotFound` when the id is not the subscriber's).

This task changes the `Subscriptions` signatures. Keep the build green: make `application.Subscriptions` return `SubscriptionList{Repositories: …, Authors: []AuthorSubscription{}}`, and make `subs_handler.go` read `.Repositories`. The behavior changes in Tasks 8 and 9. Extend the fakes in `application/fakes_test.go` and `infrastructure/http_fakes_test.go` with the new methods. A new fake method that is not used yet returns an error `"not used in this test"`.

- [ ] **Step 1: Write the failing tests** in `author_repos_test.go` against `persistence.NewTestDB(t)`:
  - `TestAuthorSubscriptionRepo_DeleteOfAnotherTokenIsNotFound`: maps `persistence.ErrNotFound` to `domain.ErrSubscriptionNotFound`.
  - `TestAuthorSubscriptionRepo_AddAndList`: domain values round-trip, `CreatedAt` in UTC.
  - `TestDeliveryRepo_ClaimAuthorsMapsRows` and `TestPullRequestRepo_ChangedSinceByAuthorsMapsRows`: the domain `PullRequest` has the stored `AuthorID` and `Repository`.
  - `TestAuthorSourceError_TextHasNoBody`: the text is exactly `feed: author source acme: forbidden (403)`.
- [ ] **Step 2: Run** `go test ./internal/feed/...`. Expected: FAIL to compile, then FAIL on the new tests.
- [ ] **Step 3: Implement** the contracts and the three adapters. `AuthorSubscriptionRepo` wraps `*persistence.FeedAuthorSubscriptions`.
- [ ] **Step 4: Run the task gate.** Expected: PASS. Existing feed tests pass unchanged except for the `.Repositories` field access.
- [ ] **Step 5: Commit** `feat(feed): author subscription contracts and store adapters`.

### Task 5: Author sources for Bitbucket and GitHub (sonnet)

**Files:**
- Create: `internal/feed/infrastructure/bitbucket_author_source.go`, `bitbucket_author_source_test.go`
- Create: `internal/feed/infrastructure/github_author_source.go`, `github_author_source_test.go`

**Interfaces:**
- Consumes: Task 3 client methods. Task 4 `AuthorSource`, `AuthorSourceError`, `AuthorIDForm`.
- Produces:
  - `NewBitbucketAuthorSource(client *bitbucket.Client) *BitbucketAuthorSource`. A nil client means "no token": every read returns `AuthorSourceError{Reason: no_token}`. `IDForm` still works.
  - `NewGitHubAuthorSource() *GitHubAuthorSource` for PR 1: every read returns `AuthorSourceError{Reason: not_supported}`. `IDForm`: digits only → `AuthorIDFormStable`. PR 2 replaces this type.

Bitbucket rules:
- `IDForm`: `^\d+:[0-9a-f-]{36}$` or `^[0-9a-f]{24}$` → `Stable`. `^\{[0-9a-f-]{36}\}$` → `Alias`. Anything else → `None`. Matching is case-insensitive.
- Status mapping: `401` → `unauthorized`, `403` → `forbidden`, `404` → `not_found`, any other error → `request_failed`. `Status` holds the code, or `0` for a network error.
- `Members` maps `Member` to `Author{ID: AccountID, Nickname, Name: DisplayName}` and keeps `Truncated`.
- `FindByID`: `404` → `(Author{}, false, nil)`. The returned `Author.ID` is always the `account_id`, also for a `{uuid}` input.
- `FindByEmail`: `bitbucket.ErrInvalidEmail` → `(nil, nil)` (no match).

- [ ] **Step 1: Write the failing tests** with an `httptest` Bitbucket fake:
  - `TestBitbucketAuthorSource_IDForm` (table): `557058:6a1b…` (36-character uuid) → Stable. 24 hex → Stable. `{6a1b…}` → Alias. `alice`, `alice@example.com`, `557058:` → None.
  - `TestBitbucketAuthorSource_MembersMapsFields`: `account_id` → `ID`, `display_name` → `Name`, `nickname` → `Nickname`.
  - `TestBitbucketAuthorSource_StatusMapping` (table: 401, 403, 404, 500): `errors.As` gives the reason and the status. The text has no body message (the fake sends `{"error":{"message":"secret-body"}}`).
  - `TestBitbucketAuthorSource_FindByAliasReturnsTheAccountID`.
  - `TestBitbucketAuthorSource_FindByIDNotFound`: `(false, nil)`.
  - `TestBitbucketAuthorSource_WithoutClientIsNoToken`: no request, reason `no_token`.
  - `TestGitHubAuthorSource_IsNotSupportedAndAcceptsNumericIDs`.
- [ ] **Step 2: Run** `go test ./internal/feed/infrastructure/ -run 'AuthorSource'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the task gate.** Expected: PASS.
- [ ] **Step 5: Commit** `feat(feed): Bitbucket author source`.

### Task 6: Author directory use case (opus)

**Files:**
- Create: `internal/feed/application/author_directory.go`, `internal/feed/application/author_directory_test.go`
- Modify: `internal/feed/application/fakes_test.go` (`fakeAuthorSource`)

**Interfaces:**
- Consumes: Task 4 `AuthorSource`, `RepositoryCatalog.List()`, `Clock`, `AuthorDirectorySettings`.
- Produces: `NewAuthorDirectory(params domain.AuthorDirectoryParams) *AuthorDirectory`, implementing `domain.AuthorDirectory`.

Rules (each is one test below):
- Organizations = the owners of `Catalog.List().Repositories` plus `Catalog.List().Organizations`, lower case, unique, sorted. No organization → `List` returns an empty list and `Resolve` returns unknown.
- Cache: one entry per organization with `members`, `truncated`, `fetchedAt`. An entry is fresh while `now - fetchedAt < CacheTTL`. Concurrent misses for one organization make one `Members` call (`singleflight.Group`, key = organization). A failed refresh with an entry serves the old entry and logs `WARN feed author directory refresh failed` (`organization`, `reason`, `status`). With no entry, the organization counts as failed and logs `WARN feed author directory unavailable` (same fields). The cache is in memory only.
- `List(query)`: the merged members of the organizations that could be read, unique by `ID`, filtered by a case-insensitive substring of `Nickname` or `Name` when `query` is not empty, sorted by `Nickname`, then `ID`. Every organization failed → `ErrAuthorDirectoryUnavailable`.
- `Resolve(value)` (value trimmed):
  1. `IDForm == Stable`: found in the cache → verified. Else `FindByID`: found → verified. `false` → unknown. An error → `AuthorLookup{Matches: [{ID: value}], Verified: false}` and `INFO feed author not verified author_id=<value>`.
  2. `IDForm == Alias`: `FindByID`. Found → verified, with `Author.ID` = the canonical `account_id`. `false` → unknown. An error → `ErrAuthorDirectoryUnavailable`.
  3. Contains `@`: `FindByEmail` for each organization. A `forbidden` error counts as no match. Any other error, with no match found → `ErrAuthorDirectoryUnavailable`.
  4. Else: exact case-insensitive `Nickname` match across the cached lists. If there is none, an exact case-insensitive `Name` match. More than one → all of them (ambiguous). None, and an organization failed or was truncated → `ErrAuthorDirectoryUnavailable`. None, and every list is complete → unknown.
- `Cached(ids)`: reads only the cache, fresh or old. It never calls the source.

- [ ] **Step 1: Write the failing tests** (fake source counts calls per organization; a fake clock moves time):
  - `TestAuthorDirectory_ListMergesOrganizationsAndSorts`: orgs `acme` (via `acme/api`) and `beta` (org tier) are both read. Duplicates by ID appear once.
  - `TestAuthorDirectory_ListFiltersByQuery`: `q=ALI` matches nickname `alice` and name `Alina Smith`, case-insensitive.
  - `TestAuthorDirectory_ListServesTheCacheWithinTheTTL`: two calls 59 minutes apart with TTL 1h → one `Members` call per org. At 61 minutes → a second call.
  - `TestAuthorDirectory_ConcurrentMissesShareOneCall`: 16 goroutines, the source blocks until all have started → `Members` called once for `acme`. Run with `-race`.
  - `TestAuthorDirectory_ListServesAnOldEntryWhenARefreshFails`: after the TTL the source returns `forbidden` → `List` still returns the old members. The log has `feed author directory refresh failed` and `reason=forbidden`, and no body text.
  - `TestAuthorDirectory_ListWithOneFailedOrganizationReturnsTheOthers`: `beta` gives `forbidden` → the `acme` members, no error, and one WARN naming `beta`.
  - `TestAuthorDirectory_ListWhenEveryOrganizationFails`: `ErrAuthorDirectoryUnavailable`.
  - `TestAuthorDirectory_ResolveNickname`, `TestAuthorDirectory_ResolveDisplayNameWhenNoNicknameMatches`, `TestAuthorDirectory_ResolveIsCaseInsensitive`.
  - `TestAuthorDirectory_ResolveAmbiguousNickname`: two members `alex` → both in `Matches`.
  - `TestAuthorDirectory_ResolveUnknownWhenEveryListIsComplete`.
  - `TestAuthorDirectory_ResolveNotFoundWithAFailedOrganizationIsUnavailable`.
  - `TestAuthorDirectory_ResolveNotFoundInATruncatedListIsUnavailable`.
  - `TestAuthorDirectory_ResolveStableIDOutsideTheWorkspaceIsVerifiedByLookup`: not in the list, `FindByID` true → verified.
  - `TestAuthorDirectory_ResolveStableIDThatTheHostDoesNotKnowIsUnknown`.
  - `TestAuthorDirectory_ResolveStableIDWhenTheHostFailsIsUnverified`: `Verified == false`, and the INFO log has `author_id`.
  - `TestAuthorDirectory_ResolveAliasStoresTheAccountID`: `{uuid}` → `Matches[0].ID == "557058:…"`.
  - `TestAuthorDirectory_ResolveEmailForbiddenIsUnknown`.
  - `TestAuthorDirectory_CachedNeverCallsTheSource`: with an empty cache → empty map, zero calls.
  - `TestAuthorDirectory_LogsNoNames`: after the cases above, the captured log has no nickname, display name, or email.
- [ ] **Step 2: Run** `go test ./internal/feed/application/ -run AuthorDirectory`. Expected: FAIL.
- [ ] **Step 3: Implement.** The cache map and its `sync.Mutex` live in `AuthorDirectory`. `singleflight` comes from `golang.org/x/sync`. Move it to a direct dependency with `go mod tidy`.
- [ ] **Step 4: Run** `go test -race -count=20 ./internal/feed/application/ -run TestAuthorDirectory_ConcurrentMissesShareOneCall`, then the task gate. Expected: PASS.
- [ ] **Step 5: Commit** `feat(feed): author directory with an in-memory cache`.

### Task 7: Author target in the PR feed (opus)

**Files:**
- Create: `internal/feed/application/author_feed.go`, `internal/feed/application/author_feed_test.go`
- Modify: `internal/feed/application/pull_requests.go`, `internal/feed/application/pull_requests_test.go`, `internal/feed/application/fakes_test.go`

**Interfaces:**
- Consumes: Task 4 `TargetFeed`, `AuthorSubscriptionStore`, `DeliveryStore.ClaimAuthors`, `PullRequestStore.ChangedSinceByAuthors`, `PullRequestStore.Repositories`, `RepositoryCatalog.Configured`.
- Produces: `NewAuthorFeed(params domain.AuthorFeedParams) *AuthorFeed` (`Target()` returns `SubscriptionTargetAuthor`). `NewPullRequests` reads `params.Targets` and sorts them by `Target()`.

Rules:
- `AuthorFeed.Claim`: list the token's author IDs. None → return `nil, nil` with no other store call. Repositories = `Catalog.Configured(PullRequestStore.Repositories())` minus `ExcludedRepositories`. None left → return with no write. Else `ClaimAuthors`.
- `AuthorFeed.Since`: the same repository rule, then `ChangedSinceByAuthors`.
- `PullRequests.Next`: repository solo claim → each target's `Claim` with `ExcludedRepositories = repositories.party` → party claim → record the fetch. The log `feed pull requests delivered` gets one count field per target, named after the target (`author=<n>`), and `count` includes them.
- `PullRequests.Since`: add each target's `Since` with the same exclusion. Remove duplicates by `(Repository, Number)` before `inDeliveryOrder`.

- [ ] **Step 1: Write the failing tests:**
  - `TestAuthorFeed_ClaimWithoutAuthorSubscriptionsCallsNothingElse`.
  - `TestAuthorFeed_ClaimExcludesPartyRepositories`: stored repos `acme/api`, `acme/web`. Excluded `acme/web` → `ClaimAuthors` gets `Repositories == ["acme/api"]`.
  - `TestAuthorFeed_ClaimSkipsUnconfiguredRepositories`.
  - `TestAuthorFeed_ClaimUsesTheTokensAuthors`: the fake store holds authors for two tokens. Only the subscriber's IDs reach `ClaimAuthors`.
  - `TestPullRequests_NextRunsTargetsBetweenSoloAndParty`: a call-order recorder shows `Claim`, `author`, `ClaimParty`.
  - `TestPullRequests_NextPassesThePartyRepositoriesAsExcluded`: the token has `acme/web` with type `party` → the target sees `ExcludedRepositories == ["acme/web"]`. With `*` of type `party`, every stored repository is excluded.
  - `TestPullRequests_NextLogsTheAuthorCount`.
  - `TestPullRequests_SinceAddsTargetsWithoutDuplicates`: the same PR from `ChangedSince` and from the target appears once.
  - `TestPullRequests_SinceExcludesPartyRepositoriesFromTargets`.
- [ ] **Step 2: Run** `go test ./internal/feed/application/ -run 'AuthorFeed|PullRequests_'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the task gate.** Expected: PASS. All existing `PullRequests` tests pass with `Targets: nil`.
- [ ] **Step 5: Commit** `feat(feed): deliver pull requests of followed authors`.

### Task 8: Subscribe to authors (sonnet, opus review)

**Files:**
- Modify: `internal/feed/application/subscriptions.go`, `internal/feed/application/subscriptions_test.go`, `internal/feed/application/fakes_test.go` (`fakeAuthorSubscriptionStore`, `fakeAuthorDirectory`)

**Interfaces:**
- Consumes: Task 4 `AuthorSubscriptionStore`, `AuthorDirectory`, the errors. Task 6 behavior through the fake.
- Produces: `Subscriptions.Add`, `List`, `ChangeType` return `SubscriptionList`. `RemoveAuthor`.

Rules of `Add`, in this order (the first failure returns, and nothing is written):
1. Invalid `Type` → `ErrInvalidType`. An empty type means solo.
2. Normalize repositories (as today) and authors (trim, drop empty, unique case-insensitive). Both empty → `ErrNoRepositories`.
3. Repositories: `UnknownRepositoriesError` as today.
4. Authors: `Resolve` each one. `ErrAuthorDirectoryUnavailable` → return it. Collect unknown values (`UnknownAuthorsError`, sorted) and ambiguous ones (`AmbiguousAuthorsError`, in request order). Unknown wins over ambiguous.
5. Repository cap (as today), then the author cap: existing author IDs + new unique IDs > 200 → `ErrTooManyAuthorSubscriptions`.
6. Write repositories (as today), then authors with `CreatedAt = clock.Now().UTC()`. A second-write error returns a wrapped error. The first write stays.
7. Log `feed author subscriptions added` (`user`, `token_id`, `count`) when `count > 0`. Return `List`.

`RemoveAuthor` logs `feed author subscription removed` (`user`, `token_id`, `author_id`). `ChangeType` keeps its behavior and returns the full `SubscriptionList`.

- [ ] **Step 1: Write the failing tests:**
  - `TestSubscriptions_AddAuthorsByNickname`: stores the resolved ID. `List` shows it.
  - `TestSubscriptions_AddRepositoriesAndAuthorsTogether`.
  - `TestSubscriptions_AddAuthorsOnlyIgnoresType`: `Type: party` with only authors → no error, no repository row, no `SetType` call.
  - `TestSubscriptions_AddUnknownAuthorAddsNothing`: an unknown author plus a valid repository → `UnknownAuthorsError{["bob"]}`, and both stores have zero `Add` calls.
  - `TestSubscriptions_AddAmbiguousAuthorListsCandidates`.
  - `TestSubscriptions_AddUnknownWinsOverAmbiguous`.
  - `TestSubscriptions_AddWhenTheDirectoryIsUnavailableAddsNothing`.
  - `TestSubscriptions_AddUnverifiedStableIDIsStored`.
  - `TestSubscriptions_AddTwoValuesForOneAuthorAddsOneRow`.
  - `TestSubscriptions_AddAuthorCap`: 199 stored + 2 new → `ErrTooManyAuthorSubscriptions`. 199 stored + 1 new + 1 already stored → OK. Repository subscriptions do not count.
  - `TestSubscriptions_AddEmptyRepositoriesAndAuthorsIsNoRepositories`.
  - `TestSubscriptions_AddKeepsRepositoriesWhenTheAuthorWriteFails`: the author store `Add` fails → a wrapped error, and the repository row exists.
  - `TestSubscriptions_RemoveAuthorOfAnotherTokenIsNotFound`.
  - `TestSubscriptions_ChangeTypeReturnsAuthorsToo`.
- [ ] **Step 2: Run** `go test ./internal/feed/application/ -run Subscriptions_`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the task gate.** Expected: PASS.
- [ ] **Step 5: Commit** `feat(feed): subscribe to authors`.

### Task 9: HTTP routes (sonnet)

**Files:**
- Create: `internal/feed/infrastructure/authors_handler.go`, `authors_handler_test.go`
- Modify: `internal/feed/infrastructure/subs_handler.go`, `subs_handler_test.go`, `routes.go`, `routes_test.go`, `http_fakes_test.go`

**Interfaces:**
- Consumes: Tasks 4, 6, and 8 through the domain interfaces.
- Produces: `NewRoutes(params domain.RoutesParams) []httpx.Route` with two more routes: `AuthorsPattern` and `RemoveAuthorSubscriptionPattern`.

Shapes (JSON keys exact):
- `GET /api/v1/authors?q=` → `200 {"authors":[{"id","nickname","name"}]}`. `name` and `nickname` use `omitempty`. `ErrAuthorDirectoryUnavailable` → `503 {"error":"author_directory_unavailable"}`.
- `POST /api/v1/subs` body: `repositories`, `type`, `authors` (all optional, unknown fields still refused).
- `GET`, `POST`, and `PATCH /api/v1/subs` → `{"subscriptions":[…as today…],"authors":[{"id","author_id","nickname","name","created_at"}]}`. `authors` is always present (`[]` when empty). `nickname` and `name` come from `Authors.Cached(ids)`, with `omitempty`.
- Errors: `400 {"error":"unknown_author","authors":[…]}`, `400 {"error":"ambiguous_author","matches":[{"query","candidates":[{"id","nickname","name"}]}]}`, `503 author_directory_unavailable`, `400 too_many_subscriptions` for `ErrTooManyAuthorSubscriptions`.
- `DELETE /api/v1/subs/authors/{id}` → `204`. An id that is not a positive integer, unknown, or another token's → `404 not_found`.
- Every new response has `Cache-Control: no-store`, like the other feed routes.

- [ ] **Step 1: Write the failing tests:**
  - `TestSubsHandler_ListKeepsTheSubscriptionsShape` (golden): `assert.JSONEq` on the full body `{"subscriptions":[{"id":17,"repository":"acme/api","type":"solo","created_at":"2026-10-27T16:40:12Z"}],"authors":[]}`.
  - `TestSubsHandler_ListAddsCachedNames`: one author with a cached name, and one without → the second has no `nickname` and no `name` key.
  - `TestSubsHandler_AddAuthorsOnly`, `TestSubsHandler_AddUnknownAuthor`, `TestSubsHandler_AddAmbiguousAuthor`, `TestSubsHandler_AddDirectoryUnavailableIs503`, `TestSubsHandler_AddTooManyAuthors`.
  - `TestSubsHandler_RemoveAuthor` (table: `204`, `abc` → 404, `0` → 404, not found → 404).
  - `TestAuthorsHandler_ListPassesTheQuery`, `TestAuthorsHandler_UnavailableIs503`, `TestAuthorsHandler_NoStore`.
  - `TestRoutes_AuthorRoutesDoNotShadowTheRepositoryDelete`: on a real `http.ServeMux`, `DELETE /api/v1/subs/7` reaches `Remove`, and `DELETE /api/v1/subs/authors/7` reaches `RemoveAuthor`.
- [ ] **Step 2: Run** `go test ./internal/feed/infrastructure/ -run 'Handler|Routes'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the task gate.** Expected: PASS.
- [ ] **Step 5: Commit** `feat(feed): author routes in the agent API`.

### Task 10: Wiring and the doctor check (sonnet)

**Files:**
- Modify: `internal/feed/module.go`, `internal/feed/module_test.go`
- Modify: `internal/runtime/module.go`, `internal/runtime/feed.go`, `internal/runtime/module_test.go`
- Modify: `internal/diagnostics/domain/interfaces.go`, `internal/diagnostics/application/doctor.go`, `doctor_test.go`
- Create: `internal/diagnostics/infrastructure/author_directory_probe.go`, `author_directory_probe_test.go`
- Modify: `cmd/notifycat-doctor/main.go`

**Interfaces:**
- Consumes: everything above.
- Produces:
  - `feed.Module` provides `AuthorSubscriptionRepo` as `AuthorSubscriptionStore`, `application.NewAuthorDirectory` as `AuthorDirectory`, and `application.NewAuthorFeed` as `TargetFeed` in group `feed_targets`. `pullRequestsParams` gets `Targets []domain.TargetFeed \`group:"feed_targets"\``. `feed.NewRoutes(fx.In params) []httpx.Route` builds `domain.RoutesParams`. Runtime registers it with `AsAgentAPIRoutes(feed.NewRoutes)` in place of `feedinfra.NewRoutes`.
  - Runtime: `persistence.NewFeedAuthorSubscriptions`. `provideAuthorSource(httpClient, cfg) feeddomain.AuthorSource`: Bitbucket with a token → `NewBitbucketAuthorSource(client)`. Bitbucket without a token → `NewBitbucketAuthorSource(nil)`. GitHub → `NewGitHubAuthorSource()`. `provideAuthorDirectorySettings(cfg) feeddomain.AuthorDirectorySettings{CacheTTL: cfg.AuthorCacheTTL}`.
  - `diagnosticsdomain.AuthorDirectoryProbe { Check(ctx) validationdomain.CheckResult }`. `NewDoctor(snapshot, validator, authorProbe)`. A nil probe adds no section. Otherwise `Run` appends `Section{Name: "agent api", Checks: [probe.Check(ctx)]}` after `mappings`.
  - `diagnosticsinfra.NewBitbucketAuthorDirectoryProbe(client *bitbucket.Client, workspaces []string)`: check name `author directory`. Each workspace lists its first page → `OK`, `"<n> workspaces readable"`. Any failure → `WARN`, `"<workspace>: <reason> (<status>)"` for each failed one, joined with `, `. It never returns `FAIL`. `diagnosticsinfra.NewSkippedAuthorDirectoryProbe(detail string)` → `SKIP`.
  - `cmd/notifycat-doctor`: agent API off → nil probe. Bitbucket without a token → skipped, `"BITBUCKET_TOKEN not set"`. GitHub → skipped, `"not supported for GitHub yet"`. Workspaces = the orgs of `provider.Entries()`, lower case and unique.

- [ ] **Step 1: Write the failing tests:**
  - `TestModule_ProvidesTheAuthorTarget`: the built `PullRequests` has exactly one target, `author`.
  - `TestProvideAuthorSource` (table: Bitbucket with token, Bitbucket without token, GitHub) → concrete type and `IDForm` of a sample value.
  - `TestDoctor_AgentAPISectionComesLast`, `TestDoctor_WithoutAuthorProbeHasNoAgentAPISection`.
  - `TestBitbucketAuthorDirectoryProbe_AllReadableIsOK`, `TestBitbucketAuthorDirectoryProbe_OneForbiddenIsWarn` (detail names the workspace and `forbidden (403)`, no body text), `TestBitbucketAuthorDirectoryProbe_NeverFails`.
- [ ] **Step 2: Run** `go test ./internal/feed/ ./internal/runtime/ ./internal/diagnostics/... -run 'Module|AuthorSource|Doctor|Probe'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the task gate.** Expected: PASS, including every existing runtime integration test.
- [ ] **Step 5: Commit** `feat(feed): wire author subscriptions and the doctor check`.

### Task 11: End-to-end flow with a Bitbucket fake (sonnet)

**Files:**
- Create: `internal/runtime/integration_authors_test.go`

**Interfaces:**
- Consumes: `buildFeedApp`, `agentAPIConfig`, `redeemAgentToken`, `request`, `githubSignature`, `primeLock`, `seedsToMappings`, `weekdayClock`, `testAdminKey` from the existing runtime tests.
- Produces: helpers in this file only: `bitbucketMembersFake` (an `httptest.Server`), `bitbucketFeedConfig(t, fake) config.Config`, `deliverBitbucketPullRequest(t, public, payload) int`, `bitbucketPullRequestCreated(number int, accountID string) string`.

The fake follows the Bitbucket docs and the real response checked on 2026-11-25:
- `GET /2.0/workspaces/acme/members`: page 1 has `alice` (`557058:aaaaaaaa-…`, "Alice Doe") and `alex` (`557058:bbbbbbbb-…`). Its `next` is the absolute URL of page 2. Page 2 has a second `alex` (`557058:cccccccc-…`) and `bob`. The envelope has `size`, `page`, `pagelen`, `next`, and `values[].user` with `type`, `account_id`, `uuid`, `nickname`, `display_name`, `links`.
- `GET /2.0/users/{id}`: `200` for an outside contributor `557058:dddddddd-…`, `404` for others.
- Each request must carry Basic auth `bot@example.com:bb-token`. Else `401`. The fake counts requests per path.
- Config: `GitProvider: bitbucket`, `BitbucketBaseURL: fake.URL + "/2.0"`, `BitbucketToken`, `BitbucketAuthEmail`, `BitbucketWebhookSecret`, mapping `acme/api`, lock primed with the Bitbucket provider, `AuthorCacheTTL: time.Hour`.

- [ ] **Step 1: Write the failing tests:**
  - `TestIntegration_FollowAnAuthorFlow`: redeem a token. `GET /api/v1/authors?q=ali` lists `alice`. `POST /api/v1/subs {"authors":["alice"]}` → `200`, `authors[0].author_id` is alice's ID with `nickname` `alice`. A signed `pullrequest:created` for `acme/api#7` by alice → poll returns `[7]`. Poll again → `[]`. The members route was read once (cache).
  - `TestIntegration_RepositoryAndAuthorMatchComesOnce`: subscribe to `acme/api` and to `alice`. One PR by alice → the first poll returns it once.
  - `TestIntegration_AmbiguousNicknameAcrossPages`: `alex` → `400 ambiguous_author` with two candidates (one from each page).
  - `TestIntegration_FollowAnOutsideContributorByID`: `557058:dddddddd-…` → `200`, and a PR by that ID is delivered.
  - `TestIntegration_PartyMemberGetsAFollowedAuthorsPROnlyOnTheirTurn`: two tokens both have type `party` on `acme/api` with `party_reviewers: 1`. Token A also follows alice. Token B fetches first and takes the PR → token A's poll returns `[]`. Copy the turn setup from `TestIntegration_ReviewPartyDeliversWithinTheCap`.
  - `TestIntegration_NonMemberFollowerDoesNotChangeTheParty`: token C (no repository subscription) follows alice. Tokens A and B form a party on `acme/api`, cap 1. C gets the PR. Exactly one of A and B gets it.
  - `TestIntegration_AuthorsWithoutATokenIs503`: no `BITBUCKET_TOKEN` → `GET /api/v1/authors` is `503`. `POST` with a stable ID → `200`. `POST` with `alice` → `503`.
  - `TestIntegration_StartupCleanupKeepsAuthorSubscriptions`: seed an author row and a subscription to an unmapped repository, then start → the author row stays.
  - `TestIntegration_AuthorLogsHaveNoNames`: the captured log of the flow test has no `Alice Doe`, no `alice` as a nickname value, and no email.
- [ ] **Step 2: Run** `go test ./internal/runtime/ -run 'Integration_.*Author|Integration_FollowAn|Integration_RepositoryAndAuthor|Integration_Ambiguous|Integration_PartyMember|Integration_NonMember'`. Expected: FAIL before Task 10 is merged, PASS after it. If it passes at once, break `ExcludedRepositories` in `PullRequests.Next` and show that the party test fails, then restore it.
- [ ] **Step 3: Run the task gate** and `go test -race ./...`. Expected: PASS.
- [ ] **Step 4: Commit** `test(runtime): author subscriptions end to end with a Bitbucket fake`.

---

## Deviations from the spec

1. **Cache location.** The spec has a `CachedAuthorDirectory` decorator over a host adapter. The plan splits the directory into a host port (`AuthorSource`, one adapter per host) and a host-neutral use case (`application.AuthorDirectory`) that holds the cache and the resolve rules. The reason: the resolve rules and the partial-failure rule are then written once, and PR 2 (GitHub) adds only an `AuthorSource`.
2. **`IsStableID` becomes `IDForm`.** A Bitbucket `{uuid}` must be looked up before it is stored, because `author_id` holds the `account_id`. A boolean cannot say "look up first".
3. **`SinceQuery` stays as it is.** Targets get their own `TargetSinceQuery` with `ExcludedRepositories`, so the repository `ChangedSince` and `ReceivedSince` paths do not change.
4. **Party exclusion is computed in the application.** `AuthorFeed` removes the excluded repositories before the SQL. The SQL takes one repository list, so `ClaimAuthors` has no `NOT IN`.
5. **`NewRoutes` takes `domain.RoutesParams`.** With the author directory it needs four inputs. The project rule asks for a DTO above three.
6. **Default TTL constant.** `DefaultAuthorCacheTTL` lives in `routing/domain` next to the party settings, because `config` already reads its defaults and parsers from there. The spec put it in `feed/domain`.
7. **Doctor.** The doctor check uses the Bitbucket client directly in `diagnostics/infrastructure`, not the feed directory, because `notifycat-doctor` builds its use cases in `main` without fx. A missing token gives `SKIP`. The spec named only `OK` and `WARN`.
8. **Truncated list.** The spec has a page cap but no rule for a cut list. The plan treats a cut list like a failed workspace for "not found" (`503`).

## Inputs for the technical writer

- New routes and shapes: Task 9. Error codes: `unknown_author`, `ambiguous_author`, `author_directory_unavailable`, `too_many_subscriptions` (authors).
- Resolve order and the `503` rules: Task 6.
- Party rule and "a PR comes once": Global Constraints and Task 7.
- Config key `agent_api.author_cache_ttl` (default `1h`, range `1m` to `24h`).
- Token: add `read:workspace:bitbucket` to the scoped API token table in `docs/bitbucket-webhook.md`. Repository and workspace access tokens were not tested. An email works only for a workspace admin.
- Logs: `feed author subscriptions added`, `feed author subscription removed`, `feed author not verified`, `feed author directory unavailable`, `feed author directory refresh failed`, and the `author` count on `feed pull requests delivered`.
- Doctor: the `agent api` section with the `author directory` check.
- `docs/security.md`: a stolen token also reads the names and nicknames of workspace members.
- GitHub in PR 1: `GET /api/v1/authors` gives `503`. A numeric ID can be followed.
