# Doctor

`notifycat-doctor` is the preflight diagnostics binary. Run it in your deployment environment to verify that Notifycat is wired correctly **before** your git host fires a real webhook. It complements `notifycat-config validate`: the config validator only checks per-entry Slack and git-host coverage, while the doctor adds runtime config, database, and mappings health on top.

## Usage

```sh
# Preflight: config + database + mappings file
notifycat-doctor

# Preflight + Slack + webhook checks for one repository
notifycat-doctor owner/repo
```

Exit code is `0` when every check passes (neither `SKIP` nor `WARN` counts as a failure) and `1` otherwise.

## What it checks

| Section | Check | Notes |
| --- | --- | --- |
| `config` | webhook secret | `GITHUB_WEBHOOK_SECRET` or `BITBUCKET_WEBHOOK_SECRET`, matching `git_provider`. Reports `set` / `missing` only — secret values are **never** printed. |
| `config` | `SLACK_BOT_TOKEN` | Same as above. |
| `config` | `cleanup.message_ttl_days` | Must be `> 0`; the server refuses to start otherwise. |
| `config` | `database.url` | Non-empty; actual reachability is the next section's job. |
| `config` | `server.domain` | Derives the public webhook URL (`https://$domain/webhook/<provider>`) the operator pastes into the git host. `OK` prints that URL; a scheme/path or malformed host is a `FAIL` with a hint; unset is a `SKIP` (expected for local dev / tunnels). |
| `database` | `open` | Opens the SQLite database and pings the underlying connection. Reports the DSN that was used. |
| `mappings` | `file` | Loads the YAML via the same parser the server uses. Surfaces schema errors and missing files. |
| `mappings` | `entries` | Number of parsed entries (`0` is allowed — the server boots and routes nothing). |
| `mappings` | `path routing` | Only when some tier uses [per-path routing](monorepo.md). `OK` when the read token (`GITHUB_TOKEN` / `BITBUCKET_TOKEN`) is set (path rules active); `SKIP` when it is unset (rules inert — PRs route to the repository tier). |
| `owner/repo` | `mapping` / `channel-format` / `slack-auth` / `slack-channel` / `webhook` | Only when a positional argument is given. Delegates to `internal/validation` — same checks `notifycat-config validate owner/repo` runs. A per-path channel adds its own `slack-channel <id>` membership check. `webhook` is advisory: it reports `WARN`, not `FAIL`. |
| `agent api` | `author directory` | Printed last, only when `agent_api.enabled` is `true`. See [Agent API checks](#agent-api-checks). |

## Output format

```
[config]
  OK    GITHUB_WEBHOOK_SECRET — set
  OK    SLACK_BOT_TOKEN — set
  OK    cleanup.message_ttl_days — 30 days
  OK    database.url — file:/data/notifycat.db
[database]
  OK    open — file:/data/notifycat.db
[mappings]
  OK    config — /etc/notifycat/config.yaml
  OK    entries — 4 entries
[octo/widget]
  OK    mapping
  OK    channel-format
  OK    slack-auth
  OK    slack-channel
  OK    webhook
```

With `agent_api.enabled: true`, the report ends with the `agent api` section:

```
[agent api]
  OK    author directory — 2 workspaces readable
```

`FAIL` and `WARN` lines include a remediation hint in the `— detail` suffix. A `WARN` means functionality is limited for that repository (its PR events won't arrive, or webhook coverage couldn't be confirmed) while the server itself is healthy — it does not affect the exit code.

## Agent API checks

The `agent api` section appears only when `agent_api.enabled` is `true`. It has one check, `author directory`. The doctor prints this section last. The check tells you if [author subscriptions](agent-api.md#follow-your-peers) can read the members of your Bitbucket workspaces. It reads one member page for each workspace in your `mappings:`. It never fails the report. `SKIP` and `WARN` do not change the exit code.

| Result | Detail | Meaning |
| --- | --- | --- |
| `OK` | `N workspaces readable` | Notifycat can read the members of every mapped workspace. |
| `SKIP` | `BITBUCKET_TOKEN not set` | No read token. Names, emails, and `{uuid}` values give `503`. Plain account IDs still work. |
| `SKIP` | `not supported for GitHub yet` | `git_provider` is `github`. |
| `SKIP` | `no mapped workspaces` | `mappings:` has no repository. |
| `WARN` | `<workspace>: <reason> (<status>)` | Notifycat cannot read the members of that workspace. A line lists each failing workspace. The status is missing when Bitbucket gave no answer. |

For a `WARN`, find the reason in this table:

| Reason | What you do |
| --- | --- |
| `unauthorized (401)` | The auth scheme does not match the token type. See [Bitbucket API 401](troubleshooting.md#bitbucket-api-401). |
| `forbidden (403)` | The token cannot read the members. Check the scope `read:workspace:bitbucket`. See [Bitbucket scopes](bitbucket-webhook.md#author-subscriptions-agent-api). |
| `not_found (404)` | The workspace does not exist or the token cannot see it. Check the workspace name in `mappings:`. |
| `request_failed` | Bitbucket or the network failed. Run the doctor again. The detail has the status when Bitbucket answered. |

The check does not test the email filter. See [Email lookup](agent-api.md#email-lookup). It also does not test the users route, so `OK` does not prove the scope `read:user:bitbucket`.

## Production-safe usage

The doctor is **safe to run in production**:

- No `os.Args` parsing beyond a single positional repository name.
- Reads config from `config.yaml` and secrets from environment variables (and `.env` for local dev). Secret values are never written to stdout, stderr, or logs.
- Opens the SQLite database read-write but performs **no migrations** and **no writes** — the open + ping happens, then
  the connection is closed.
- Per-repository Slack checks call `auth.test` and `conversations.info` only (read-only Slack API methods).
- The webhook-coverage check, when a read token is set, lists hooks via the git host's REST API. Read-only.
- The `author directory` check reads one member page of each mapped Bitbucket workspace. Read-only.

Recommended deployment hooks:

```sh
# Pre-deploy gate in CI
notifycat-doctor || exit 1

# Per-repository smoke test after an operator change to config.yaml
notifycat-doctor "$REPO" || exit 1
```

## When the doctor disagrees with `notifycat-config validate`

They share the same Slack + git-host checking code (the `internal/validation` domain). Differences in output indicate one of:

- Different environment (the doctor and the validator read the same `config.yaml`, but a stale lock file can mask issues only the doctor surfaces — the doctor does not consult the lock).
- The config file is unreadable. The doctor surfaces this in the `mappings` section and then skips the per-repository checks; `notifycat-config validate` refuses to start.

When in doubt, prefer the doctor for pre-deploy gating and `notifycat-config validate` for operator workflows around `config.yaml` edits.

## Related

- [CLI → notifycat-smoke](cli.md#notifycat-smoke) — once the doctor is green, `./notifycat smoke <org>/<repo>` posts a real signed event end-to-end and confirms a Slack message is delivered.
- [Configuration](configuration.md) — every environment variable the doctor inspects.
- [Mappings schema](mappings.md) — the section the `mappings` checks parse.
- [CLI → notifycat-config](cli.md#notifycat-config) — failure-mode remediation for the per-repository Slack + webhook checks.
