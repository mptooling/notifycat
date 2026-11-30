# Author subscriptions in the agent feed

Status: draft, waiting for Pavlo's approval. Base: `origin/main` at `9d1a9ca` (release 0.32.0, review parties merged).

## Intent

A tech lead wants every new PR that their peers open in a mapped repository. Today an agent token follows repositories only. This feature adds a second kind of subscription: follow an author. The token then gets each matching PR once, also when a repository subscription and an author subscription both match it.

The design must let more subscription kinds come later, for example a team or a label. It must also let more git hosts come later. Bitbucket comes first and GitHub second. The two PRs release at most one week apart.

## Requirements from Pavlo

Functional:

1. FR 1: an abstraction layer that can be extended.
2. FR 2: the first adapter is Bitbucket, the second is GitHub. They come in separate PRs, released at most one week apart.
3. FR 3: good docs for the user.
4. FR 4: good UX to subscribe.
5. FR 5: as few new config items as possible.

Non-functional:

1. NFR 1: no regression.
2. NFR 2: testable end to end.

## Goals

1. A token can follow authors through the existing `/api/v1/subs` routes.
2. A token can pick an author from a list that the git host gives, or type a name. Notifycat checks a typed name against the git host.
3. A PR goes to a token at most once, whatever number of subscriptions match it.
4. One domain port per extension axis: subscription targets and git-host author directories.
5. Clear docs for the developer (how to follow a peer) and for the operator (one token scope, one optional setting).

## Non-goals

- Teams, groups, or labels as a target. The port allows them later.
- A party mode for author subscriptions. An author subscription has no `type`. In the token's party repositories the party rule decides (see "Party rule").
- Slack DMs. The paused spec `2026-10-20-personalized-notifications-design.md` stays paused and is not part of this work.
- Tools in the review-bot MCP server outside this repo.
- A stored copy of author names or emails.
- Matching on anything other than the git host's stable author ID.
- An admin view of who follows whom.

## Anti-goals

- A change to how repository subscriptions, the startup cleanup, or the PR response behave today (NFR 1).
- A change to party turns or to the party code.
- A write call to the git host. The author directory only reads.
- An author name or email in the database or in a log line.

## Constraints

- Hexagonal layers, uber/fx, and the rules in `CLAUDE.md` and `ARCHITECTURE.md`.
- One git host per deployment (`git_provider`). Matching is host-neutral because `feed_pull_requests.author_id` already holds the host's stable ID (Bitbucket `account_id`, GitHub numeric user ID).
- The feed records PRs of mapped repositories only. So an author subscription covers only "registered" PRs.
- SQLite write lock rules (memory `notifycat-sqlite-write-lock`): a claim writes first, reads few columns, and passes lists as one `json_each(?)` argument.
- The existing subscription field `type` (`solo` or `party`) keeps its meaning. The new concept has a different name: **target** (`repository` or `author`).

## Facts about the git hosts

From the Bitbucket OpenAPI file (`https://api.bitbucket.org/swagger.json`) and the docs page that Pavlo shared:

- `GET /2.0/workspaces/{workspace}/members` lists the members. The response is paged (`next`). The docs show `fields=values.user.account_id`, so each member has an `account_id`.
- It needs the API-token scope `read:workspace:bitbucket`, or the OAuth scope `account`.
- A filter by email (`q=user.email IN ("a@b.c")`) works only for a workspace admin, an integration, or a workspace access token.
- `nickname` "is not guaranteed to be unique". A typed nickname can match more than one member.
- `GET /2.0/users/{selected_user}` takes only an `account_id` or a `{uuid}`. Bitbucket has no lookup by nickname.

Checked with a real call (2026-11-25, workspace `cover42`, scoped Atlassian API token with HTTP Basic, as in the "Free-plan fallback" of `docs/bitbucket-webhook.md`):

- Status `200`.
- Each `values[].user` has `account_id`, `display_name`, `links`, `nickname`, `type`, and `uuid`. So a nickname can be resolved.
- The page has `next`, `page`, `pagelen`, `size`, and `values`.

Still not checked, so the docs must not promise them: a repository access token or a workspace access token on this route, and the `401` and `403` bodies. The adapter maps `401` and `403` by status code only.

GitHub:

- `GET /orgs/{org}/members` lists the members of an org. Private members need a token with org member read access. Otherwise it lists public members only.
- `GET /users/{login}` gives the numeric `id` of a login. It works with any token, and with no token.
- A repository owner can be a user, not an org. Then `/orgs/{owner}/members` gives `404`.

## Approaches

1. **Separate author store and a target port (picked by Pavlo).** New table `feed_author_subscriptions`. A domain port `TargetFeed` that each new target implements. The existing repository code stays as it is. The cost: authors have their own ID space, so they get their own delete route.
2. One table with a `target` column. One list and one delete route. The cost: each existing query, the startup cleanup, the 200 cap, and the party logic must filter by `target`. A missed filter deletes author rows at startup or puts them in a party.

Pavlo picked approach 1 because it keeps the regression risk low.

## Decisions by Pavlo

- Approach 1.
- A developer can pick an author from a list, or type a new one. Notifycat checks a typed author against the git host.
- Use the Bitbucket workspace members route as the author list.
- `GET /api/v1/authors` can return names to token holders. Notifycat stores no names. The directory only reads.
- Notifycat keeps the git host's answer in memory. The default time is one hour, and the operator can change it.

## Design

### Domain model (`internal/feed/domain`)

`enums.go`:

```go
type SubscriptionTarget string

const (
	SubscriptionTargetRepository SubscriptionTarget = "repository"
	SubscriptionTargetAuthor     SubscriptionTarget = "author"
)
```

`models.go`:

- `Author{ID, Nickname, Name string}`. `ID` is the git host's stable ID. `Nickname` is the Bitbucket `nickname` or the GitHub `login`. `Name` is the display name, empty when the host gives none.
- `AuthorSubscription{ID int64, TokenID, AuthorID string, CreatedAt time.Time}`.
- `SubscriptionRequest` gains `Authors []string`. `Type` applies to `Repositories` only.
- `SubscriptionList{Repositories []Subscription, Authors []AuthorSubscription}`. `Subscriptions.List` and `Subscriptions.Add` return it.
- `AuthorMatch{Query string, Candidates []Author}` for an ambiguous typed author.
- `TargetClaim{TokenID string, DeliveredAt time.Time, ExcludedRepositories []string}`. `ExcludedRepositories` are the token's party repositories.

`errors.go`:

- `UnknownAuthorsError{Authors []string}`.
- `AmbiguousAuthorsError{Matches []AuthorMatch}`.
- `ErrAuthorDirectoryUnavailable`.
- `ErrTooManyAuthorSubscriptions`.

`constants.go`:

- `MaxAuthorSubscriptionsPerToken = 200`, counted apart from repository subscriptions.
- `AuthorsPattern = "GET /api/v1/authors"`, `RemoveAuthorSubscriptionPattern = "DELETE /api/v1/subs/authors/{id}"`, `AuthorQueryParameter = "q"`.
- `DefaultAuthorDirectoryCacheTTL = time.Hour`.

### Ports (`internal/feed/domain/interfaces.go`)

```go
// AuthorDirectory reads the people who can author pull requests from the git host. It never writes.
type AuthorDirectory interface {
	// List returns the authors of every configured organization or workspace, sorted by nickname.
	// It returns ErrAuthorDirectoryUnavailable when the git host cannot be read.
	List(ctx context.Context) ([]Author, error)
	// Resolve finds the authors one typed value can mean: a stable ID, a nickname, a display name, or an email.
	Resolve(ctx context.Context, query string) ([]Author, error)
	// IsStableID reports whether a value has the form of the host's author ID, so it can be stored without a lookup.
	IsStableID(value string) bool
}

// AuthorSubscriptionStore persists the authors that tokens follow.
type AuthorSubscriptionStore interface {
	List(ctx context.Context, tokenID string) ([]AuthorSubscription, error)
	Add(ctx context.Context, subscriptions NewAuthorSubscriptions) (int, error)
	// Delete returns ErrSubscriptionNotFound when the id is not the token's.
	Delete(ctx context.Context, tokenID string, id int64) (AuthorSubscription, error)
}

// TargetFeed selects pull requests for a token by one subscription target other than repository.
type TargetFeed interface {
	Target() SubscriptionTarget
	// Claim delivers the matching pull requests not yet delivered to the token, at most once each.
	Claim(ctx context.Context, claim TargetClaim) ([]PullRequest, error)
	// Since returns matching pull requests changed, or delivered to the token, at or after the time.
	Since(ctx context.Context, query SinceQuery) ([]PullRequest, error)
}
```

The repository target stays in the existing code paths (`claimSolo`, `claimParty`, `ChangedSince`, `ReceivedSince`). It is not moved behind `TargetFeed` in this work, because a move risks a regression. A later target, such as a team, is one new `TargetFeed` plus its store.

### Delivery (`internal/feed/application/pull_requests.go`)

`PullRequestsParams` gains `Targets []TargetFeed`. fx gives them as a value group (`group:"feed_targets"`).

`Next` order:

1. Repository solo claim (as today).
2. Each `TargetFeed.Claim`, in a fixed order.
3. Party claim (as today).
4. Record the fetch, log, and merge with `inDeliveryOrder` (as today).

**Party rule (Pavlo).** The token's PR list is the unique set from all its subscriptions. Party mode applies after that, to the part of the set in the token's party repositories. Those PRs are split between the party members by the existing turn rule.

So the author target never claims a PR in a repository where the token has a `party` subscription (also through `*` with type `party`). The party claim delivers it, on the token's turn, as today. In every other configured repository the author target delivers the PR solo. This includes a party repository where the token is not a party member.

Results:

- The party code does not change. An author delivery can only happen where the token is not a party member, so it never changes a party's candidates or counts.
- A PR still comes once, because `feed_deliveries` has one row per (token, PR).
- `PullRequests.Next` already knows the token's party repositories (`resolveRepositories`). It passes them in `TargetClaim.ExcludedRepositories`, and `TargetClaim` gains this field.

`Since` adds the result of each `TargetFeed.Since` and removes duplicates by `(repository, number)` before `inDeliveryOrder`. `SinceQuery` gains `ExcludedRepositories` too, so an author `Since` never returns a PR of the token's party repositories. For those, `ReceivedSince` decides, as today.

### Author target (`internal/feed/application/author_feed.go`)

`AuthorFeed` implements `TargetFeed`:

- It reads the token's author IDs from `AuthorSubscriptionStore`. With none, it returns at once and writes nothing.
- It limits the match to configured repositories: `PullRequestStore.Repositories` filtered through `RepositoryCatalog.Configured`, the same way as the `*` subscription.
- `Claim` calls `DeliveryStore.ClaimAuthors` (new method). `Since` calls `PullRequestStore.ChangedSinceByAuthors` (new method).

Persistence (`internal/platform/persistence/feed.go`):

```sql
INSERT INTO feed_deliveries (token_id, repository, number, delivered_at)
SELECT ?, repository, number, ? FROM feed_pull_requests
WHERE author_id IN (SELECT value FROM json_each(?))
  AND repository IN (SELECT value FROM json_each(?))
ON CONFLICT DO NOTHING RETURNING repository, number
```

The claim writes first, then reads the inserted keys, like `Claim` today. `ON CONFLICT DO NOTHING` on the `feed_deliveries` primary key removes duplicates across targets.

### Subscriptions (`internal/feed/application/subscriptions.go`)

`Add(ctx, subscriber, SubscriptionRequest)`:

1. At least one of `Repositories` and `Authors` is not empty. Else `ErrNoRepositories` (code `invalid_body`, as today).
2. Repositories: the existing checks, unchanged.
3. Authors: normalize (trim, de-duplicate, case-insensitive). For each value:
   - The directory resolves it. One match: store its ID. No match: add to `UnknownAuthorsError`. More than one: add to `AmbiguousAuthorsError` with the candidates.
   - The directory is not available and `IsStableID(value)` is true: store the value without a check, and log `feed author not verified`.
   - The directory is not available and the value is not a stable ID: `ErrAuthorDirectoryUnavailable`.
4. Any check error: nothing is added, for repositories and authors alike. All checks run before the first write. The two stores then write in turn, repositories first. A database failure on the second write returns `500` and keeps the first write. A retry of the same request is safe, because both stores skip rows that exist. The repository write path does not change.
5. Cap: `MaxAuthorSubscriptionsPerToken`. Authors already followed do not count.

`Remove` for authors: `RemoveAuthor(ctx, subscriber, id)`.

### Author directory adapters (`internal/feed/infrastructure`)

`BitbucketAuthorDirectory` (PR 1):

- Workspaces = the orgs of `mappings:` (explicit repositories and org tiers), lower case.
- `List`: `platform/bitbucket.Client.ListWorkspaceMembers(ctx, workspace)` for each workspace. Page through `next`, with `pagelen=100` and a page cap (proposal: 50 pages). Merge by `account_id`.
- One workspace of several fails (for example, a workspace token reads only its own workspace): `List` returns the members of the workspaces it could read, and logs `WARN` with the workspace. It returns `ErrAuthorDirectoryUnavailable` only when no workspace could be read.
- `Resolve` order: exact `account_id` or `{uuid}`, then exact nickname, then exact display name (all case-insensitive). A value with `@` uses the email filter. Bitbucket allows it only for a workspace token or an admin. A `403` there means "unknown", with a hint in the docs.
- A typed nickname, name, or email that matches no one gives `unknown` only when every workspace was read. When a workspace failed, it gives `ErrAuthorDirectoryUnavailable`, because the person can be a member of that workspace.
- A stable ID that is not in the member list: `GET /2.0/users/{account_id}` (or `{uuid}`). Found: accept it. This covers outside contributors with repository access only. `404`: `unknown`. Any other failure: accept it without a check, as in the rule for an unavailable directory.
- `IsStableID`: the Bitbucket `account_id` form (`<digits>:<uuid>`, or 24 hex characters).
- No token, `401`, `403`, or a network error: `ErrAuthorDirectoryUnavailable`, and `WARN feed author directory unavailable reason=<no_token|unauthorized|forbidden|request_failed>`.

`GitHubAuthorDirectory` (PR 2):

- `List`: `GET /orgs/{org}/members` for each org. An owner that gives `404` is a user, so the list has no members for it.
- `Resolve`: exact numeric ID, then login through `GET /users/{login}`.
- `IsStableID`: digits only.

In PR 1, a GitHub deployment gets an `UnsupportedAuthorDirectory`. It always returns `ErrAuthorDirectoryUnavailable` (reason `not_supported`). A developer can still follow a numeric GitHub ID. PR 2 replaces it.

### Cache (`CachedAuthorDirectory`)

- A decorator over the host adapter. It implements the same port. The cache holds one entry per workspace or org, in memory only.
- TTL from `agent_api.author_cache_ttl`, default `1h`.
- Concurrent misses for one workspace make one call (`singleflight`).
- A failed refresh with a stale entry serves the stale entry and logs `WARN`. With no entry, it returns `ErrAuthorDirectoryUnavailable`.
- `Resolve` reads the cached list first. It calls the host only for an email, or for a stable ID or `{uuid}` that the list does not have.
- A restart clears the cache. Nothing goes to SQLite.

### HTTP (`internal/feed/infrastructure`)

`GET /api/v1/authors[?q=ali]`:

```json
{"authors":[{"id":"557058:2f1c…","nickname":"alice","name":"Alice Doe"}]}
```

- `q` filters by nickname or name, case-insensitive substring.
- Sorted by nickname.
- `503 author_directory_unavailable` when the directory is not available.

`POST /api/v1/subs`:

```json
{"repositories":["acme/api"],"type":"solo","authors":["alice","557058:2f1c…"]}
```

- `repositories` or `authors` must be a non-empty list. Unknown fields still give `400 invalid_body`.
- `400 unknown_author` with `{"error":"unknown_author","authors":["bob"]}`.
- `400 ambiguous_author` with `{"error":"ambiguous_author","matches":[{"query":"alex","candidates":[{"id":"…","nickname":"alex","name":"Alex A"},…]}]}`.
- `503 author_directory_unavailable` for a typed value that is not a stable ID while the directory is not available.
- `400 too_many_subscriptions` for more than 200 authors.

`GET /api/v1/subs` and the `POST` response:

```json
{
  "subscriptions":[{"id":17,"repository":"acme/api","type":"solo","created_at":"…"}],
  "authors":[{"id":3,"author_id":"557058:2f1c…","nickname":"alice","name":"Alice Doe","created_at":"…"}]
}
```

- `subscriptions` keeps its shape, so existing agents still parse it.
- `nickname` and `name` come from the cache when it has them, and are left out when it does not. This route never calls the git host, so a cold cache does not slow it.

`PATCH /api/v1/subs` changes the `type` of repository subscriptions only. Author subscriptions are always solo. Its response has the same shape as `GET`, with `authors`.

`DELETE /api/v1/subs/authors/{id}`: `204`, or `404 not_found`, as the repository delete.

`GET /api/v1/subs/prs`: no change in shape.

### Persistence

Migration `00013_feed_author_subscriptions.sql`:

```sql
CREATE TABLE feed_author_subscriptions (
    id         INTEGER  PRIMARY KEY,
    token_id   TEXT     NOT NULL REFERENCES access_tokens(id) ON DELETE CASCADE,
    author_id  TEXT     NOT NULL,
    created_at DATETIME NOT NULL,
    UNIQUE (token_id, author_id)
);
CREATE INDEX feed_pull_requests_author ON feed_pull_requests(author_id);
```

The startup cleanup does not touch this table. An author has no mapping. A token revoke removes its rows through the cascade.

### Config

`agent_api.author_cache_ttl`: default `1h`. Text in the form of `party_deadline` (`30m`, `2h`). Range `1m` to `24h`. A value outside the range fails startup. Parsed in `routing/domain` next to `ParsePartyDeadline`.

The token is the existing `BITBUCKET_TOKEN` (or `GITHUB_TOKEN`). The only new operator step is one more scope or permission on that token.

### Wiring

- `feed/module.go`: provide `AuthorSubscriptionRepo`, `AuthorFeed` into the `feed_targets` group, and the directory by `git_provider`, wrapped in `CachedAuthorDirectory`.
- The new routes exist only with `agent_api.enabled: true`, like the other feed routes.

### Diagnostics

`notifycat-doctor` gets one new check: "author directory". The doctor has no agent API section yet, so the builder adds one. The check reads every workspace. `OK` when each one lists members. `WARN` with the failed workspaces and the reason otherwise. It never fails, so startup and validation do not change.

### Logs

Author IDs only. No names, nicknames, or emails, and no typed values that did not resolve.

```
INFO feed author subscriptions added user=alice token_id=… count=2
INFO feed author subscription removed user=alice token_id=… author_id=557058:…
WARN feed author directory unavailable reason=forbidden
INFO feed author not verified token_id=… author_id=557058:…
```

`feed pull requests delivered` gains `author=<count>`.

### Docs

- `docs/agent-api.md`: new section "Follow an author" with three steps (list, subscribe, poll). It also covers the errors and the rule "a PR comes once".
- `docs/bitbucket-webhook.md`: add `read:workspace:bitbucket` to the scope table of the scoped API token (the checked path). For repository and workspace access tokens, say that the author list was not tested with them. The email limit.
- `docs/github-webhook.md` (PR 2): org member read access.
- `docs/configuration.md`: `agent_api.author_cache_ttl`.
- `docs/security.md`, "What a stolen token gets": also the names and nicknames of workspace members.
- `docs/operations.md`: the new log lines.
- `README.md` and `docs/features.md`: one line each. `CLAUDE.md`: the feed row in the domain table.

## Delivery

1. **PR 1, `feat(feed): follow pull request authors (Bitbucket)`**: everything above except the GitHub adapter. On a GitHub deployment, `GET /api/v1/authors` gives `503`, and a numeric ID can be followed.
2. **PR 2, `feat(feed): GitHub author directory`**: `GitHubAuthorDirectory`, its platform client methods, docs. Release at most one week after PR 1.

## Tests

- Unit, with fakes that copy the store behavior (memory `task-review-rubric-fakes-and-tests`):
  - Resolve: ID, uuid, nickname, display name, email, unknown, ambiguous, case.
  - Add: mixed repositories and authors, nothing added on any error, cap, directory not available with an ID and with a nickname.
  - Next: a PR matched by repository and author comes once. An author PR in a repository where the token is a party member comes only through the party claim, on the token's turn. An author PR in a party repository where the token is not a member comes solo, and the party's turns and counts do not change. An unconfigured repository never matches.
  - Since: authors included, no duplicates.
  - Cache: TTL, one call for concurrent misses, stale on error.
  - Bitbucket client: paging, page cap, `401` and `403` mapping.
- Persistence with `persistence.NewTestDB(t)`: `ClaimAuthors` at most once under concurrent calls, `json_each` with more than 32,766 IDs, the cascade on token delete, the cleanup keeps author rows.
- Regression: all existing feed, party, and runtime tests pass unchanged. A golden test pins the `subscriptions` array shape.
- End to end in `internal/runtime` (NFR 2): a Bitbucket fake serves `/2.0/workspaces/{workspace}/members` with a `next` page. Flow: redeem a token, `GET /api/v1/authors`, subscribe by nickname, send a signed `pullrequest:created` webhook for that `account_id`, poll and get the PR once, poll again and get nothing. Plus the "repository and author both match" case and the `503` case with no token.
- Manual: `just serve` against a real Bitbucket workspace with a scoped token.

## Calls made by the designer (check these)

1. A partial workspace failure gives a partial list. A typed name that is not found then gives `503`, not `unknown_author`.
2. A stable ID that is not a workspace member is checked with `GET /2.0/users/{id}`. Outside contributors can be followed.
3. "Nothing is added" covers check errors. A database failure on the second write keeps the first write. A retry is safe.
4. `GET /api/v1/subs` reads author names from the cache only and never calls the git host.
5. The first fetch after an author subscription returns that author's PRs that are already open. This is the same as a repository subscription.
6. The 16 KiB body limit stays. 200 author IDs fit in it.

## Left to the builder

- The exact page cap and `pagelen` for large workspaces.
- Where `ListWorkspaceMembers` and the GitHub member calls live in `platform/*` clients.
- The fixed order of `TargetFeed` claims when more targets exist.
