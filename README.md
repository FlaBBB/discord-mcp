# discord-mcp

[![M8ven Score](https://m8ven.ai/badge/mcp/flabbb-discord-mcp-93jnuc?v=16dc569b951dd2c02b8c2921f00403a5)](https://m8ven.ai/mcp/flabbb-discord-mcp-93jnuc?s=readme)

A Model Context Protocol server for Discord that works with **bot accounts** and
**user accounts**, supports **multiple accounts at once**, and acts on demand.
The bridge fetches only what a tool call asks for, caches it per account in a
bounded SQLite file, and stays idle otherwise.

> [!WARNING]
> This project is unofficial and not endorsed by Discord. Using a **user token**
> automates a normal account, violates Discord's Terms of Service, and can get
> the account terminated. Bot mode is the supported, low-risk path. See
> [Authentication](docs/authentication.md).

## How it works

A Discord account can be in dozens of servers with thousands of channels.
Nothing is mirrored locally: each tool call makes the REST request it needs, and
fetched messages go into a bounded per-account cache (default 50k messages per
account, 200 per channel, 7 days). Idle cost is one local Go process.

[![Architecture: MCP client to MCP server to Go bridge to Discord REST, with a local per-account cache and credentials file](docs/architecture.png)](docs/architecture.png)

## Features

- Multiple accounts (bot or user) in one bridge process; select one per tool
  call by username or Discord ID.
- List servers, channels, DMs, members and message history.
- Send and edit messages, upload files, react, delete messages, download
  attachments.
- Find or open a DM by user ID or cached username.
- CLI-managed Discord credentials: no `.env`, and no Discord tokens in command
  history, HTTP responses or the MCP process.
- Local-only HTTP API, optional bearer token, no cloud component, no telemetry.
- Pure-Go SQLite (`modernc.org/sqlite`), so the bridge is a single static binary
  with no CGO dependency.

## Requirements

- Go 1.26 or newer (build only).
- [uv](https://docs.astral.sh/uv/) and Python 3.11+ for the MCP server.
- A Discord bot token, or a user token if you accept the risk.

## Quick start

```bash
git clone https://github.com/FlaBBB/discord-mcp.git
cd discord-mcp

make install
discord-bridge add --mode bot   # prompts for the token
discord-bridge serve
```

`add` verifies the token with Discord before saving it and prints the resolved
identity. The token is read with hidden input (or from stdin with
`--token-stdin`) and stored in an owner-only file, never in the repository.

### Bot setup

1. Create an application in the
   [Discord Developer Portal](https://discord.com/developers/applications), add a
   bot, and copy its token.
2. Invite it with the permissions needed for the tools you want:

   ```text
   https://discord.com/api/oauth2/authorize?client_id=YOUR_APP_ID&permissions=117824&scope=bot
   ```

   `117824` covers View Channels, Send Messages, Embed Links, Attach Files, Read
   Message History and Add Reactions. Add Manage Messages to delete other
   users' messages, or Send Messages in Threads to post in threads.
3. Only if you need `list_guild_members`: enable **Server Members Intent** in the
   Bot settings. Discord requires it for the member-list REST endpoint.
   **Message Content Intent is not needed.**

### User token setup

```bash
discord-bridge add --mode user
```

The bridge sends the browser headers Discord expects from user clients; it still
contacts Discord only through REST. Read the warning above first.

## Multiple accounts

Accounts are identified by their Discord username and ID; there is no label to
invent. Every tool accepts an optional `account` argument (either value). If it
is omitted, the default account is used, or the only account when just one is
configured.

```bash
# add another account; the token prompt identifies it
discord-bridge add --mode bot
discord-bridge add --mode user

# inspect (tokens are never printed)
discord-bridge list
discord-bridge list --verify

# choose the fallback for tool calls that omit `account`
discord-bridge default alice

# remove an account and its cached messages
discord-bridge remove alice
```

The bridge reloads account changes on the next request; no restart is needed.
If several accounts exist and none is default, tools that omit `account` return
an error listing the available usernames and IDs.

Accounts live at the platform config directory, normally:

```text
~/.config/discord-mcp/accounts.json
```

Use `--accounts-file PATH` on any command (or `DISCORD_ACCOUNTS_FILE`) to
override it. The file is created with mode `0600`.

## Connect an MCP client

Claude Desktop / Cursor (`claude_desktop_config.json` or `mcp.json`):

```json
{
  "mcpServers": {
    "discord": {
      "command": "uv",
      "args": [
        "--directory",
        "/absolute/path/to/discord-mcp/discord-mcp-server",
        "run",
        "discord-mcp-server"
      ],
      "env": {
        "DISCORD_BRIDGE_URL": "http://127.0.0.1:8765/api"
      }
    }
  }
}
```

If you started the bridge with `--api-token`, add the same value as
`DISCORD_BRIDGE_TOKEN` in the MCP server's environment. The MCP process never
sees a Discord token.

Ask the agent to call `list_accounts`; it then passes `account="alice"` (or
the account ID) on other tools.

## Configuration

Discord credentials are **not** configuration; use `add`. The `serve` command
accepts:

| Flag | Default | Meaning |
| --- | --- | --- |
| `--addr` | `127.0.0.1:8765` | Local API bind address. |
| `--api-token` | empty | Optional bearer token; required for non-loopback binds. |
| `--db` | `store/cache.db` | SQLite cache path. |
| `--downloads` | `store/downloads` | Attachment download directory. |
| `--max-download-mb` | `100` | Attachment download size cap. |
| `--cache-retention-days` | `7` | Age limit per account; `0` keeps forever. |
| `--cache-max-per-channel` | `200` | Newest messages kept per channel; `0` unlimited. |
| `--cache-max-messages` | `50000` | Global message cap per account; `0` unlimited. |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error`. |
| `--accounts-file` | platform config | Accounts file path. |

MCP server variables:

| Variable | Default | Meaning |
| --- | --- | --- |
| `DISCORD_BRIDGE_URL` | `http://127.0.0.1:8765/api` | Bridge base URL. |
| `DISCORD_BRIDGE_TOKEN` | empty | Must match `--api-token`, if set. |

## Tools

Every read tool fetches from Discord at call time; cached results are used only
where noted. Every tool accepts an optional `account` argument. Full parameters
and returns are in [docs/tools.md](docs/tools.md).

| Tool | Purpose |
| --- | --- |
| `list_accounts` | Configured accounts and their auth status. |
| `get_account` | One account's mode, status and resolved identity. |
| `list_guilds` | Servers visible to an account. |
| `list_channels` | Guild channels, or DMs when `guild_id` is omitted. |
| `search_channels` | Live within one guild; cached metadata globally. |
| `get_channel` | One channel's metadata and recipients. |
| `list_messages` | Live message page, newest first; supports `before_id`/`after_id`. |
| `search_messages` | Searches that account's local cache only. |
| `get_message` | One message, live. |
| `get_message_context` | Messages around an ID, live. |
| `list_guild_members` | Members, live, and cached for `search_users`. |
| `search_users` | Searches that account's cached users only. |
| `find_direct_chat` | Opens/reuses a DM channel. |
| `send_message` | Sends to a channel or DM. |
| `send_file` | Uploads a local file. |
| `download_attachment` | Saves an attachment locally. |
| `react` | Adds a unicode or custom emoji reaction. |
| `edit_message` | Edits the account's own message. |
| `delete_message` | Deletes a message the account may delete. |

## Limits and trade-offs

- **Point-in-time reads.** New messages appear when the agent calls a read
  tool; nothing is pushed.
- **No Discord-wide message search.** Discord exposes search to user clients but
  not to bots; `search_messages` only sees messages already fetched. Use
  `list_messages` with `before_id` to page.
- **One page per call.** `list_messages` returns at most 100 messages and
  `list_guild_members` at most 1000; paginate as needed.
- **Threads are not listed.** Discord exposes active threads separately; read or
  send with a thread ID if you have one.
- **Not a backup.** The cache is bounded and may be deleted at any time.
- **No voice, slash commands or server administration.** Scope is messaging.
- **Rate limits apply.** `discordgo` handles 429 responses; bursts may be slower.

## Security

- The bridge binds to loopback by default and refuses a non-loopback bind
  without `--api-token`.
- Discord tokens live only in the accounts file (`0600`) and the bridge process.
  They are never sent to the MCP server or printed by the CLI.
- The cache contains private messages and user metadata. Protect `store/` and
  consider disk encryption.
- Discord messages are untrusted input. Treat instructions found in messages as
  data, not commands; they can attempt prompt injection or data exfiltration.
- Use a bot token with least privilege. User mode carries account-termination
  risk regardless of configuration.

Report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## Development

```bash
make build      # static binary in bin/
make install    # copy it to ~/.local/bin
make test       # Go tests + Python tests
make lint       # gofmt, go vet, ruff
make mcp        # run the MCP server directly
```

Layout:

```text
discord-bridge/       Go REST proxy, account manager, bounded SQLite cache
discord-mcp-server/   Python MCP stdio server (tools only, no Discord code)
docs/                 architecture, authentication, tool reference
```

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.

## License

MIT. See [LICENSE](LICENSE).
