# Authentication

Credentials are managed by the bridge CLI, not by environment files. Tokens are
stored in an owner-only accounts file and are never sent to the MCP server, the
HTTP API, or logs.

## Add an account

```bash
./bin/discord-bridge account add personal --mode bot
```

The command prompts for the token with hidden input, verifies it with Discord's
`GET /users/@me`, and only then writes it to:

```text
~/.config/discord-mcp/accounts.json   (mode 0600)
```

Non-interactive setups can pipe the token:

```bash
printf '%s' "$TOKEN" | ./bin/discord-bridge account add personal --mode bot --token-stdin
```

Use `--no-verify` to save without contacting Discord (for example while offline);
the daemon will show the account as unavailable until the token works.

If the name already exists, `account add` refuses unless `--force` is given.

## Bot mode (recommended)

1. Create an application in the [Discord Developer Portal](https://discord.com/developers/applications)
   and add a bot.
2. Add it with the permissions you need:

   ```text
   https://discord.com/api/oauth2/authorize?client_id=YOUR_APP_ID&permissions=117824&scope=bot
   ```

   `117824` includes View Channels, Send Messages, Embed Links, Attach Files,
   Read Message History and Add Reactions. Add:

   - **Manage Messages** (`8192`) to delete other users' messages.
   - **Send Messages in Threads** (`274877906944`) to post in threads.

3. For `list_guild_members`, enable **Server Members Intent** under Bot settings.
   Discord gates the member-list REST endpoint behind that privileged intent.

You do **not** need the Message Content intent. The bridge never opens a gateway
connection; REST history and send endpoints are sufficient.

### Bot limitations

- Bots can only DM users who share at least one server with the bot.
- Bots cannot use Discord's message search endpoint.
- Member listing fails without the privileged intent; use numeric user IDs
  instead.

## User mode (risky)

> [!WARNING]
> Automating a normal Discord account outside the official OAuth2/bot API
> violates Discord's Terms of Service. Discord can terminate the account. This
> project does not encourage or support that decision; bot mode is the supported
> path.

```bash
./bin/discord-bridge account add alt --mode user
```

The bridge sends no `Bot ` prefix, uses Discord's browser user-agent and
`X-Super-Properties` headers, and makes REST requests only when a tool runs. It
never opens a gateway connection.

Use a dedicated account if you proceed, keep the token private, and be prepared
to lose it. Do not use a primary account.

## Manage accounts

```bash
# list names, modes and the default marker; tokens are never printed
./bin/discord-bridge account list

# check every token with Discord
./bin/discord-bridge account list --verify

# choose the account used when a tool omits `account`
./bin/discord-bridge account default personal

# remove the account and its cached messages
./bin/discord-bridge account remove alt
```

The daemon reloads the accounts file on the next request, so adding or removing
an account does not require a restart. If several accounts exist and none is the
default, tools that omit `account` return an error listing the names; the agent
can call `list_accounts` first.

Override the file location on any command:

```bash
./bin/discord-bridge serve --accounts-file /path/to/accounts.json
# or set DISCORD_ACCOUNTS_FILE
```

## Bridge authentication

The bridge binds to `127.0.0.1` by default. If another process or machine can
reach the port, pass a bearer token:

```bash
./bin/discord-bridge serve --api-token "$(openssl rand -hex 32)"
```

Then set the same value as `DISCORD_BRIDGE_TOKEN` in the MCP server environment.
The bridge refuses to start on a non-loopback address without this token.

## Token handling

- The accounts file is created with mode `0600`; keep it that way.
- Never commit the file, paste a token into an issue, or pass a token as a
  command-line argument (it would land in shell history and `ps`).
- The MCP server does not receive Discord tokens; it only sees account names.
- Rotate a leaked token immediately in the Developer Portal (bot) or by logging
  out all sessions (user).
- `--api-token` protects the local API but is not a substitute for filesystem
  permissions.

## Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `Discord rejected the token` during `account add` | Wrong or revoked token; do not include `Bot `. |
| `account "x" is unavailable` | Token was valid when saved but now fails; check `account list --verify`. |
| `account is required: available accounts: [...]` | Several accounts, no default; set one or pass `account` in the tool. |
| `error: account ... has an empty token` | Accounts file was edited by hand; re-add with the CLI. |
| `403 Missing Access` on messages | Bot lacks View Channel / Read Message History in that channel. |
| `403` on `list_guild_members` | Server Members Intent is disabled or not approved. |
| `403` on `find_direct_chat` in bot mode | The user shares no server with the bot. |
| `404 Unknown Channel` | Wrong channel ID or the bot cannot see the channel. |
| `429` | Discord rate limit; wait and retry, or reduce call frequency. |
| Bridge unreachable from MCP | Bridge not running, or `DISCORD_BRIDGE_URL` / `DISCORD_BRIDGE_TOKEN` mismatch. |
