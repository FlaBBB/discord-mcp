# Tool reference

All IDs are Discord snowflakes and must be passed as strings. Every account-scoped
tool accepts an optional `account` argument: the Discord username or ID. If it is
omitted, the bridge uses its default account, or the only configured account. Call
`list_accounts` first when several accounts are configured.

Read tools call Discord's REST API at invocation time; "cache" is noted where a
tool cannot see data that was never fetched.

## Accounts

### `list_accounts()`

Returns every configured account without tokens:

```json
[{"id": "...", "username": "alice", "global_name": "Alice", "mode": "user",
  "default": true, "authenticated": true,
  "account": {"id": "...", "username": "alice", "display_name": "Alice"}}]
```

An account with an invalid or revoked token includes `error` and
`authenticated: false`; other accounts keep working.

### `get_account(account=None)`

Returns one account's `{authenticated, mode, account, uptime_seconds}`.
Omit `account` to use the default.

## Servers

### `list_guilds(query=None, limit=100, account=None)`

One REST page of servers (`limit` max 200), optionally filtered by name.
Returns `[{id, name, icon_url, member_count}]`. Servers beyond the first page are
not returned; narrow with `query` if needed.

### `list_channels(guild_id=None, limit=200, account=None)`

With `guild_id`: returns that server's channels sorted by position.
Without it: returns open DM and group-DM channels, most recently active first.
Each channel includes `id`, `type`, `kind`, `name`, `display_name`, `topic`,
`parent_id`, `position`, and DM `recipients`.

### `search_channels(query, guild_id=None, limit=50, account=None)`

With `guild_id`: fetches the server's channels live and filters by name.
Without it: searches only channel metadata already cached for that account.
Discord has no global channel-name search endpoint.

### `get_channel(channel_id, account=None)`

Fetches one channel live, including DM recipients.

## Messages

### `list_messages(channel_id, limit=50, before_id=None, after_id=None, account=None)`

Live page of messages, newest first. `limit` is capped at 100. Page older
history by passing the oldest returned `id` as `before_id`.

### `search_messages(query, channel_id=None, limit=50, account=None)`

Searches **only that account's local cache**, optionally within one channel.
Discord does not expose message search to bots. Messages must first be fetched
with `list_messages`, `get_message`, or `get_message_context`. Page with
`list_messages` to search further back.

### `get_message(channel_id, message_id, account=None)`

Fetches one message live.

### `get_message_context(channel_id, message_id, before=5, after=5, account=None)`

Fetches messages around `message_id` in one request using Discord's `around`
parameter. Returns chronological order. `before` and `after` are each capped at
50.

## People

### `list_guild_members(guild_id, limit=100, account=None)`

Live member page (`limit` max 1000). Results are cached so `search_users` can
find them. Bots need the Server Members privileged intent enabled.

### `search_users(query, limit=25, account=None)`

Searches **that account's cached users only**: message authors, DM recipients,
and members loaded with `list_guild_members`.

### `find_direct_chat(recipient, account=None)`

`recipient` is a numeric user ID or a cached username/display name. Opens or
reuses the DM channel and returns it. Bots can only DM users who share a server
with the bot.

## Sending

### `send_message(channel_id=None, recipient=None, content, reply_to=None, mention_everyone=False, account=None)`

Pass exactly one of `channel_id` or `recipient`. `content` is required.
`reply_to` must be a message ID in the same channel. User mentions are parsed;
`@everyone`/`@here` requires `mention_everyone=true`. Returns the sent message.

### `send_file(channel_id=None, recipient=None, path, content=None, reply_to=None, account=None)`

Uploads a local file. `path` is read by the bridge, so it must exist on the
machine running `discord-bridge`. `content` is an optional caption.

### `download_attachment(channel_id, message_id, index=0, account=None)`

Downloads one attachment to the bridge's `--downloads` directory and returns
`{path, filename, size, content_type, message_id, attachment_index}`. The
absolute `path` can be read by a local MCP client. Size is capped by
`--max-download-mb`.

### `react(channel_id, message_id, emoji, account=None)`

Adds a reaction. Use a unicode emoji (`👍`) or a custom emoji as `name:id`.

### `edit_message(channel_id, message_id, content, account=None)`

Edits a message sent by the selected account.

### `delete_message(channel_id, message_id, account=None)`

Deletes a message the account is allowed to delete. The local cache row is
removed too.

## Response notes

- Timestamps are RFC 3339 UTC.
- `is_from_me` is true when the message author is the selected account.
- Attachments include `url`, `proxy_url`, `filename`, `content_type`, and
  `size`.
- Reactions are snapshots from the fetch that populated the message.
- Deleted messages are not represented; they disappear from the cache.
