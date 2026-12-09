# Architecture

## Goals

- Let an MCP agent read and write Discord through a small local daemon.
- Work with bot tokens and user tokens, and with several accounts at once.
- Keep idle cost near zero: no gateway connection, no polling, no background
  message ingestion.
- Keep disk usage bounded per account, even for accounts in very large servers.
- Keep Discord tokens out of the MCP process and out of the HTTP API.

## Non-goals

- Realtime notifications or an always-current local mirror.
- Voice, slash commands, automod, or server administration.
- A Discord-wide search index.
- Running without a local trust boundary.

## Components

```mermaid
flowchart LR
  Client["MCP client<br/>Claude, Cursor, Codex"] -->|"stdio MCP"| MCP["discord-mcp-server<br/>Python · pure tool layer"]
  MCP -->|"JSON over HTTP<br/>127.0.0.1:8765<br/>?account=name"| Bridge["discord-bridge<br/>Go"]
  Bridge -->|"REST, per tool call"| Discord["discord.com/api/v10"]
  Bridge --> Accounts[("accounts.json<br/>0600")]
  Bridge --> Cache[("SQLite<br/>per-account cache")]
```

### `discord-bridge` (Go)

- Owns Discord credentials, loaded from the accounts file.
- Maintains one `discordgo` REST session per account, created lazily from the
  file and reused for rate-limit state.
- Exposes a local JSON API; every scoped endpoint takes `?account=name`.
- Performs REST calls for each tool request, caching only what it fetched.
- Reloads the accounts file when its mtime/size changes, so `account add/remove`
  takes effect without a restart.
- Runs cache pruning per account at startup and every six hours.

### `discord-mcp-server` (Python)

- Speaks MCP over stdio using `mcp[cli]`.
- Maps each MCP tool to one bridge HTTP request and forwards the optional
  `account` argument.
- Adds no Discord logic, credentials, or storage.

## Account management

The CLI writes `accounts.json`; the daemon only reads it.

```json
{
  "version": 1,
  "default": "personal",
  "accounts": [
    {"name": "personal", "mode": "bot", "token": "..."},
    {"name": "alt", "mode": "user", "token": "..."}
  ]
}
```

- The file is created with mode `0600` in the platform config directory.
- Names match `[A-Za-z0-9][A-Za-z0-9._-]{0,31}` and are unique.
- Tokens are never logged or returned by the API.
- `account add` can verify a token with Discord before saving.
- Removing an account also deletes that account's cached rows.
- The daemon authenticates new/changed accounts on reload. A broken token marks
  only that account unavailable; others keep serving.

## Request flow

```mermaid
sequenceDiagram
  participant Agent
  participant MCP as MCP server
  participant B as discord-bridge
  participant D as Discord REST
  Agent->>MCP: list_messages(account="personal", channel_id)
  MCP->>B: GET /api/channels/{id}/messages?account=personal
  B->>B: resolve account, reuse REST session
  B->>D: GET /channels/{id}/messages
  D-->>B: message page
  B->>B: upsert into that account's bounded cache
  B-->>MCP: JSON messages
  MCP-->>Agent: tool result
```

A send follows the same path with `POST /channels/{id}/messages`. The response
message is cached and returned.

## Why not the gateway?

A gateway connection receives every event for every guild the account can see.
For user accounts that can be dozens of servers and thousands of channels, and
the daemon would write continuously. It would also need privileged intents,
reconnect handling, and event ordering, all for data that is usually read on
demand.

The trade-off is explicit: there is no push. An agent that needs fresh messages
calls `list_messages`; new DMs are discovered by `list_channels`. This keeps the
daemon cheap and predictable.

## Cache design

The cache is an optimization and a short-lived working set, not a source of
truth. Every row is scoped by an `account` column, and every query filters by it.

Tables:

- `guilds`, `channels`, `users` — metadata from list/get calls.
- `messages` — pages explicitly fetched by the agent.

Bounds, enforced per account:

| Limit | Default | Enforcement |
| --- | --- | --- |
| Message age | 7 days | Delete older rows every 6h. |
| Messages per channel | 200 | Keep the newest N by timestamp/ID. |
| Total messages | 50,000 | Delete oldest rows for that account. |

Additional rules:

- The same channel fetched by two accounts is cached twice; permissions and
  visible history may differ.
- Delete operations remove cached rows immediately.
- Attachment bytes are never cached automatically. `download_attachment` writes
  one file under `store/downloads/`.
- SQLite uses WAL, `synchronous=NORMAL`, a 5s busy timeout, and incremental
  auto-vacuum so pruning returns pages without a full rewrite.

## Concurrency and rate limits

- The HTTP server handles tool requests concurrently; SQLite serializes writes.
- Each account has its own `discordgo` session and rate limiter.
- 429/`Retry-After` handling is delegated to `discordgo`.
- The bridge does not retry failed tool calls itself; the MCP client can retry.
- No request queue or worker pool exists, so an idle bridge consumes no CPU.

## Error mapping

| Condition | HTTP |
| --- | --- |
| Invalid input, unknown/ambiguous account | 400 |
| Missing local row (rare; cache lookups only) | 404 |
| Discord returned 401/403/404/429 | passed through |
| Discord 5xx or network failure | 502 |

The MCP server turns non-2xx responses into `BridgeError` with the bridge's
message, so the agent sees an actionable error instead of a stack trace.

## Resource profile

- One Go binary, no CGO, no gateway sockets.
- One Python stdio process per MCP client session.
- Idle: HTTP listener + occasional six-hour cache prune.
- Active: one REST call per tool invocation, bounded response sizes, bounded
  cache writes.

The bridge is designed for a home server or laptop, not a multi-tenant service.
