# Troubleshooting

Start from the symptom. Each row links to a runbook on this page or to the page that owns the fix.

| Symptom | Start at |
| --- | --- |
| Opened a PR — **nothing in Slack** | [No message for a new PR](#no-message-for-a-new-pr) |
| Webhook delivery returns **401** | [Webhook returns 401](#webhook-returns-401) |
| Delivery returns **200** but Slack didn't change | [200 OK, no Slack change](#200-ok-no-slack-change) |
| A review happened but **no reaction** appeared | [No reaction on a review](#no-reaction-on-a-review) |
| Server **exits immediately** on startup | [Server exits at startup](#server-exits-at-startup) |
| Server **boots** but logs `startup validate warning` | [Startup validate warnings](#startup-validate-warnings) |
| HTTPS / **certificate** not issued | [Certificate failures](#certificate-failures) |
| **Database** errors, or the DB "disappeared" after an upgrade | [Database issues](#database-issues) |
| `validate` / `reconcile` gets **401 from the Bitbucket API** | [Bitbucket API 401](#bitbucket-api-401) |
| Digest **never posts**, lists **already-merged PRs**, or posts more than expected | [Digest surprises](#digest-surprises) |
| Following an author gives **`503`**, **`unknown_author`**, or no names | [Author subscriptions fail](#author-subscriptions-fail) |

Not sure where the problem is? Run the [preflight tools](#verify-the-whole-path) first — they localize most faults in under a minute.

## No message for a new PR

You opened a pull request and the channel stayed silent. Two quick checks before any webhook plumbing:

- **Draft PRs are silent by design.** A draft posts nothing until it's marked ready for review.
- **Dependabot and Renovate PRs look different.** They post one compact line instead of the "please review" message — easy to scan past. See [What you see in Slack](features.md#dependabot-and-renovate-compacted).

Neither applies? Open the webhook's **delivery history** on the git host (GitHub: repository **Settings → Webhooks → Recent Deliveries**; Bitbucket: **Repository settings → Webhooks → View requests**). What you find there picks the runbook:

| Delivery history shows | Meaning | Runbook |
| --- | --- | --- |
| No delivery at all | The git host never sent it — no webhook covers this repository, or the PR events aren't subscribed. Boot logs `startup validate warning` for exactly this case when a read token is set. | Register or fix the webhook: [GitHub](github-webhook.md) · [Bitbucket](bitbucket-webhook.md) |
| Delivery failed — timeout or connection error | The request never reached the server: DNS, ingress, or TLS. | `curl -i https://your-domain/healthz`, then [Certificate failures](#certificate-failures) |
| `401` | The signature check failed. | [Webhook returns 401](#webhook-returns-401) |
| `200`, but still no message | The server received it and deliberately ignored it — usually `no_mapping`. | [200 OK, no Slack change](#200-ok-no-slack-change) |

## Webhook returns 401

401 means the HMAC-SHA256 signature check failed before the payload was even parsed: the secret configured on the webhook doesn't match the one in `.env` (`GITHUB_WEBHOOK_SECRET` or `BITBUCKET_WEBHOOK_SECRET`).

1. Copy the exact secret from the webhook settings page — no trailing whitespace, and **byte-identical** in both places. Paste, don't retype.
2. In `.env`, store it unquoted (Bitbucket) or single-quoted if it contains shell-special characters (GitHub via Compose): quotes that reach the value become part of the secret and break the HMAC.
3. Restart after editing: `docker compose restart notifycat`.
4. Redeliver the failed event from the webhook's delivery history and confirm a `200`.

Two provider-specific traps: Bitbucket sends **no signature header at all** when the webhook's secret field is blank — the secret is mandatory, not optional. And on either provider, a proxy that rewrites the request body invalidates the signature; the bytes must arrive exactly as signed.

To avoid this class of failure entirely, generate secrets exactly as described in [Generating the webhook secret](security.md#generating-the-webhook-secret) — a hand-made secret with `$`, `#`, quotes, or spaces is the classic cause of a 401 that survives careful re-pasting. Also remember that a deployment has exactly **one** webhook secret: if several repository webhooks were created with different secrets, the mismatched ones 401 while the rest work, and `validate` cannot catch it (the git host's API never returns a webhook's secret).

## 200 OK, no Slack change

<a id="debugging-a-200-ok-with-no-slack-change"></a>

The git host records a successful delivery whenever Notifycat returns 200 — **including when the event is intentionally ignored**. Every silent no-op leaves a structured log line, `ignored webhook event`, with a `reason` field, so this question is answerable from logs alone:

```sh
docker compose logs notifycat | grep "ignored webhook event"   # or: ./notifycat logs
```

| `reason` | Level | Meaning | Fix |
| --- | --- | --- | --- |
| `no_handler` | Debug | No handler for this event kind — fires for `synchronize` (`kind=updated`), `reopened` (`kind=reopened`), `labeled`, and other unmapped deliveries. | Expected. Set `server.log_level: debug` to see these. |
| `no_mapping` | Warn | The repository isn't covered by any `mappings:` entry. | Add the repository (or an org `"*"` tier) — see [routing](routing.md) — or remove the webhook from that repository. |
| `no_stored_message` | Info | The handler found no Slack message row for this PR — common when the PR predates Notifycat or the row was cleaned up. | Toggle the PR to draft and back to re-announce it, or wait for the next PR. |
| `already_sent` | Info | `OpenHandler` saw an existing message — idempotency. Expected on `ready_for_review` after a prior `opened`. | Nothing to fix. |

Every line also carries `handler`, `provider`, `kind` (the provider-neutral event classification — `opened`, `merged`, `changes_requested`, `unknown`, …), `repository`, and `pr`, so you can slice by any of them in a log aggregator.

If there's no `ignored webhook event` line at all, the delivery didn't reach the server — check the webhook's delivery history for the response code and your ingress logs.

## No reaction on a review

You expected ✅ / 💬 / ❗ on the PR message and nothing landed:

1. Check the logs at debug level for `skipped bot reviewer reaction`. If it's there, bot suppression fired: `reviews.ignore_ai_reviews` is `true` and the reviewer's account is a bot/app. Either accept that (it's the configured policy) or turn suppression off — see [bot reviewers](bots-and-reactions.md#bot-reviewers).
2. No suppression line? Work through [200 OK, no Slack change](#200-ok-no-slack-change) — the usual culprit is `no_stored_message` on a PR that predates Notifycat.
3. Reactions also fail when the bot isn't a **member** of the channel. `chat:write.public` covers posting, but `reactions.add` needs membership — `/invite @notifycat` in the channel, then `notifycat-config validate` to confirm.

## Server exits at startup

Notifycat fails fast on configuration it can't trust. `docker compose logs notifycat` (or the process output) names the cause:

| Log says | Cause | Fix |
| --- | --- | --- |
| `startup validation failed for N entries` | A mapping failed its `mapping`, `channel-format`, `slack-auth`, or `slack-channel` check at boot. Webhook problems never appear here — they warn instead (see [Startup validate warnings](#startup-validate-warnings)). | Run `notifycat-config validate` for per-entry detail; fix the entries in `config.yaml`. The remediation table is under [CLI → validate](cli.md#notifycat-config). |
| `these env vars are no longer read` | Pre-0.17 environment variables still set. | Remove them; their values now live in `config.yaml`. See the [0.17 migration](0.17-config-migration.md). |
| `required key git_provider is missing` / `git_provider … is invalid` | Config predates the provider switch. | Add `git_provider: github` (or `bitbucket`) — one line, see [Upgrading](upgrading.md#git_provider-is-now-required). |
| an error naming `digest.schedule` or `digest.timezone` | Invalid cron expression or unrecognized IANA zone. | Fix the value — [digest config](digest.md#schedule-and-timezone). |
| `config: agent_api.author_cache_ttl: author cache ttl …` | The value has seconds, or it is outside `1m` to `24h`. | Write hours and minutes, such as `30m` or `1h30m`. See [`agent_api`](configuration.md#agent_api). |
| `SLACK_BOT_TOKEN` / webhook-secret missing | A required secret is unset for the selected `git_provider`. | Set it in `.env` — [secrets reference](configuration.md#secrets-environment-variables-only). |

## Startup validate warnings

The server is up and healthy, but the log carries lines like:

```
level=WARN msg="startup validate warning" entry=acme/api check=webhook detail="no active webhook on acme/api points at notifycat; create one so PR events reach it"
level=WARN msg="startup validation completed with warnings" entries=acme/api
```

A warning means functionality is limited **for that entry only** — every other repository keeps posting normally. The webhook coverage check and wildcard org expansion probe state that lives on the git host, so they never abort startup.

| `detail` says | Meaning | Fix |
| --- | --- | --- |
| `no active webhook on … points at notifycat` | No hook on that repository targets `/webhook/<provider>`, so its PR events never arrive. On GitHub, an organization-level webhook also looks like this — delivery works anyway ([caveat](github-webhook.md)). | Create the webhook: [GitHub](github-webhook.md) · [Bitbucket](bitbucket-webhook.md) |
| `webhook on … is missing event(s) …` | The hook exists but doesn't subscribe to every event the dispatcher consumes, so some transitions are silent. | Edit the webhook and add the named events. |
| `listing … hooks failed: … 403 …` | Coverage is unconfirmed: the read token's identity may read the repository but not list its hooks. Delivery is unaffected. | Grant the identity write/admin on the repository ([Bitbucket](bitbucket-webhook.md#access-token-scopes)), or accept the warning. |
| `list repos in <org>: …` | A `"*"` tier could not be expanded, so **none** of that org's repositories were validated this boot. Routing still works from `config.yaml`. | Grant the read token access to the org's repositories, or retry if it was a rate limit. |

Warned entries are excluded from `config.lock` on purpose, so the same warning reappears on every boot until it turns `OK` — an unfixed warning is never silently cached away.

## Certificate failures

Applies to the Compose stack and the manual-Caddy VM install alike. First, read Caddy's own account of it:

```sh
docker compose logs caddy        # Compose
journalctl -u caddy              # host-installed Caddy
```

| Symptom in the log | Cause | Fix |
| --- | --- | --- |
| `connection refused` / `timeout` on the ACME challenge | Port 80 blocked by a firewall or security group | Open inbound TCP 80 to `0.0.0.0/0` |
| `no such host` / `NXDOMAIN` | DNS record not propagated yet | Wait; check with `dig +short notifycat.example.com` |
| `unauthorized` | DNS points at a different IP than this host | Compare `curl -s https://api.ipify.org` on the host vs `dig +short` from elsewhere |
| `rate limited` | Let's Encrypt's 5-failures-per-week limit hit | Wait it out — or debug against the staging endpoint (below) |

Port 80/443 already taken is its own failure: `sudo ss -tlnp | grep ':80\|:443'` and stop the conflicting `nginx`/`apache2`/leftover container.

**Debugging without burning rate limits** — point Caddy at the LE staging endpoint (same errors, no limits, cert untrusted by browsers). Add to the `Caddyfile` global block, restart Caddy, and remove before go-live:

```caddyfile
{
    email ops@example.com
    acme_ca https://acme-staging-v02.api.letsencrypt.org/directory
}
```

## Database issues

**`unable to open database file: out of memory (14)`** — the parent directory of `database.url` doesn't exist or isn't writable by the container user. With `file:/app/notifycat.db`, the `/app` mount must be writable: run with `--user $(id -u):$(id -g)`, or `chown 65532:65532` the directory once.

**`permission denied` on the named volume (UID 65532)** — usually after restoring a backup into the volume. One-shot fix: `docker run --rm -v notifycat_notifycat_data:/app alpine chown -R 65532:65532 /app` (check the volume name with `docker volume ls`).

**The database "disappeared" after `docker compose pull && up`** — the data is almost never gone; it's at a path outside the volume. The `notifycat_data` volume mounts at `/app`, so only paths under `/app` persist — a `database.url` like `file:/data/notifycat.db` writes to the container's ephemeral layer and vanishes on recreate. Inspect the volume (`docker run --rm -v notifycat_notifycat_data:/v alpine ls -laR /v`), point `database.url` back at the file you find, and keep it under `/app`.

**`write lock tmp: … permission denied`** — a pre-0.4.0 image quirk; upgrade to `:latest` and see [Upgrading → pre-0.4.0 layout](upgrading.md#pre-040--data-layout).

## Bitbucket API 401

A 401 from `validate`, `doctor`, or `reconcile` (not from webhook delivery) means the auth *scheme* doesn't match the token *type* — it's not a scope problem:

| Token type | Scheme | `BITBUCKET_AUTH_EMAIL` |
| --- | --- | --- |
| Repository / workspace access token | Bearer | must be **unset** |
| Scoped Atlassian API token (Free plan) | Basic | must be **set** |

Mixing them — an access token with the email set, or an API token without it — is the classic cause. Full detail and a `curl` to isolate it: [Bitbucket webhook setup → Access token & scopes](bitbucket-webhook.md#access-token-scopes).

## Digest surprises

**The digest never posts** — first check the day: **weekends are always skipped**, and so are public holidays when `digest.country` is set. Both log a line you can grep for, and neither makes a Slack call:

```
INFO skipped digest schedule="0 9 * * *" reason=weekend date=2026-07-04 weekday=Saturday
INFO skipped digest schedule="0 9 * * *" reason=holiday date=2026-12-25 country=DE holiday="1. Weihnachtstag"
```

A schedule that deliberately targets a weekend (`0 9 * * 6`) will never fire — that is not configurable. See [Weekends and holidays](digest.md#weekends-and-holidays).

Otherwise, in order of likelihood: nothing was stuck (a channel with no stuck PRs gets no digest — working as intended); the schedule fired at 9am **UTC** while your team's morning is elsewhere ([set `digest.timezone`](digest.md#schedule-and-timezone)); `digest.enabled: false` at the global or tier level; or the PRs you expected predate Notifycat — the digest only tracks PRs it announced.

**The first digest lists long-merged PRs** — rows created before the digest feature carry no open/closed marker. Run the one-time [reconcile](digest.md#reconcile).

**A digest posted on a public holiday** — check the boot log for one of two warnings:

- `digest holidays not configured` — `digest.country` is unset, so only weekends are skipped. Set it: [supported set](digest.md#supported-countries).
- `digest country not recognized` — the code is not supported (`Germany` instead of `DE`, `DE-BY` instead of `DE`). The server keeps running weekends-only rather than failing startup, and the warning lists every accepted code.

If the country *is* set correctly and the day is a regional or company holiday rather than a national one, that is a [known limit](digest.md#supported-countries).

**You expected a digest but nothing posts** — the digest is off by default. Add `digest: { enabled: true }`; a block with only `schedule:` or `timezone:` stays off, and per-repository tiers need `enabled: true` too. See [Stuck-PR digest](digest.md#its-off-by-default).

**The same channel gets several digests a day** — two repository tiers with different `digest.schedule` values post to that channel; each schedule runs independently. Align the schedules or move one repository.

## Author subscriptions fail

A tech lead follows people through the agent API, and a call fails or shows no names. Read the answer, then the log.

| Answer | First check |
| --- | --- |
| `503 author_directory_unavailable` | Look in the log for `feed author directory unavailable`. The `reason` field picks the row below. |
| `400 unknown_author` for a name | The person is not in the member list in memory. Search with `GET /api/v1/authors?q=`. A new member shows up after `agent_api.author_cache_ttl`. Use the account ID until then. |
| `400 unknown_author` for an email | The server credential cannot look up emails. Go to [Email lookup does not work](#email-lookup-does-not-work). |
| Followed authors have no `nickname` or `name` | Notifycat has not read the member list yet, or the person is not a workspace member. Call `GET /api/v1/authors` once. |
| PRs of a followed author do not arrive | Common causes are a repository outside `mappings:`, a party rule, a PR that is a draft or was open before the feed was on, and an account ID in the wrong letter case. See [A followed author sends no PRs](#a-followed-author-sends-no-prs). |

For `503`, find the `reason` in the log line and do the fix:

| `reason` | Cause | Fix |
| --- | --- | --- |
| `no_token` | `BITBUCKET_TOKEN` is not set. | Set it with the scopes `read:workspace:bitbucket` and `read:user:bitbucket`. See [Bitbucket scopes](bitbucket-webhook.md#author-subscriptions-agent-api). |
| `unauthorized` | The auth scheme does not match the token type. | See [Bitbucket API 401](#bitbucket-api-401). |
| `forbidden` | The token cannot read the members of the workspace in `organization`. | Check the scope `read:workspace:bitbucket`. Notifycat did not test access tokens for this route. A scoped API token is the tested setup. |
| `not_found` | The workspace does not exist, or the token cannot see it. | Check the workspace name in `mappings:`. |
| `request_failed` | The network or Bitbucket failed, or the answer was slow. | Wait one minute and call again. Notifycat tries again by itself after one minute. |
| `not_supported` | `git_provider` is `github`. | Follow a numeric GitHub user ID instead of a name. |

Run `notifycat-doctor` to check the read for every workspace. See [Agent API checks](doctor.md#agent-api-checks).

A `503` can also come with no new log line. Three causes are possible:

- The 10-second budget of the request ended before Bitbucket answered. A slow read can continue for up to one minute, so a second call a minute later can work.
- A read failed less than one minute ago. Notifycat does not try again in that time and logs nothing new.
- A name is not in a member list that notifycat cut at 5,000 members. Notifycat logs nothing for this. Compare the member count of the workspace with 5,000. If it is higher, follow the person by account ID.

### Email lookup does not work

Bitbucket applies the email filter only when `BITBUCKET_TOKEN` is a workspace admin, an integration, or a workspace access token. Notifycat checks that Bitbucket applied the filter, and it gives `unknown_author` when not. No log line shows this. To fix it, use one of these credentials, or ask developers to follow people by nickname or account ID.

### A followed author sends no PRs

1. Check the repository. Notifycat records only the repositories in `mappings:`.
2. Check for a party. In a repository where the token is in a party, the party rule decides. See [Review as a party](agent-api.md#review-as-a-party).
3. Check the account ID. Compare `author_id` in `GET /api/v1/subs` with the `id` that `GET /api/v1/authors?q=<nickname>` gives. They must match letter by letter.
4. If the IDs differ in letter case, look for `feed author not verified` in the log. Delete the subscription and follow the person again.
5. Check the PR. Notifycat never lists a draft PR. It lists a PR that was open before the feed was on only after its next event. See [What notifycat records](agent-api.md#what-notifycat-records).

## Verify the whole path

Three tools, in escalating order of realism:

```sh
notifycat-config validate            # per-mapping: Slack channel, scopes, membership, webhook events
notifycat-doctor                     # + runtime config, database, mappings file health
./notifycat smoke <org>/<repo>       # forges a real signed PR event through the running server → Slack
```

The doctor proves the configuration is sound; the smoke test proves the **whole delivery path** works — real signature check, real dispatcher, real Slack post (a throwaway message titled `[notifycat smoke] …` appears in the mapped channel; delete it after). Add `--reactions` to replay a comment, approval, and merge against the synthetic PR and verify the emoji landed. See [Doctor](doctor.md) and [CLI → notifycat-smoke](cli.md#notifycat-smoke).
