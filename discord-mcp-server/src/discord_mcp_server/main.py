"""MCP tools for Discord.

Every tool maps to one request against the local discord-bridge daemon. The
bridge holds the credentials, selects an account by username or ID, performs Discord REST
calls on demand, and keeps a bounded per-account SQLite cache.
"""

from __future__ import annotations

from typing import Any
from urllib.parse import quote

from mcp.server.mcpserver import MCPServer

from .bridge import BridgeClient

mcp = MCPServer("discord")
_client = BridgeClient()


def _seg(value: str) -> str:
    return quote(str(value), safe="")


def _params(account: str | None = None, **values: Any) -> dict[str, Any]:
    params = {key: value for key, value in values.items() if value is not None}
    if account:
        params["account"] = account
    return params


def _target(channel_id: str | None, recipient: str | None) -> dict[str, str]:
    channel_id = (channel_id or "").strip()
    recipient = (recipient or "").strip()
    if bool(channel_id) == bool(recipient):
        raise ValueError("pass exactly one of channel_id or recipient")
    return {"channel_id": channel_id} if channel_id else {"recipient": recipient}


@mcp.tool()
def list_accounts() -> list[dict[str, Any]]:
    """List configured Discord accounts without exposing their tokens.

    Returns each account's ID, username, mode (bot or user), default flag, auth
    status, and resolved Discord identity. Pass the username or ID as the
    `account` argument on other tools when several accounts are configured.
    """
    return _client.get("/accounts")


@mcp.tool()
def get_account(account: str | None = None) -> dict[str, Any]:
    """Return one account's mode, auth status and resolved Discord identity.

    Omit `account` to use the bridge's default account (or the only account).
    Call this first when a tool fails, then `list_accounts` if the selection is
    rejected.
    """
    return _client.get("/account", params=_params(account))


@mcp.tool()
def list_guilds(
    query: str | None = None, limit: int = 100, account: str | None = None
) -> list[dict[str, Any]]:
    """List Discord servers (guilds) visible to an account.

    One REST page, `limit` max 200. `query` filters by server name. Use the
    returned `id` as `guild_id` in `list_channels`.
    """
    return _client.get("/guilds", params=_params(account, q=query, limit=limit))


@mcp.tool()
def list_channels(
    guild_id: str | None = None, limit: int = 200, account: str | None = None
) -> list[dict[str, Any]]:
    """List channels.

    With `guild_id`, returns that server's channels (text, announcement, voice,
    categories, forums) ordered by position. Without `guild_id`, returns DM and
    group-DM conversations ordered by recent activity.
    """
    return _client.get("/channels", params=_params(account, guild_id=guild_id, limit=limit))


@mcp.tool()
def search_channels(
    query: str,
    guild_id: str | None = None,
    limit: int = 50,
    account: str | None = None,
) -> list[dict[str, Any]]:
    """Search channel names.

    With `guild_id`, fetches that server's channels live and filters them.
    Without it, searches only channel metadata already cached by earlier calls
    (Discord has no global channel-name search endpoint).
    """
    return _client.get(
        "/channels",
        params=_params(account, q=query, guild_id=guild_id, limit=limit),
    )


@mcp.tool()
def get_channel(channel_id: str, account: str | None = None) -> dict[str, Any]:
    """Get one channel's metadata and DM recipients, live from Discord."""
    return _client.get(f"/channels/{_seg(channel_id)}", params=_params(account))


@mcp.tool()
def list_messages(
    channel_id: str,
    limit: int = 50,
    before_id: str | None = None,
    after_id: str | None = None,
    account: str | None = None,
) -> list[dict[str, Any]]:
    """Read a channel's messages live from Discord, newest first.

    Each call fetches at most 100 messages. Paginate older history with the
    `id` of the oldest message as `before_id`. Fetched messages are kept in a
    bounded local cache for `search_messages`.
    """
    return _client.get(
        f"/channels/{_seg(channel_id)}/messages",
        params=_params(account, limit=limit, before_id=before_id, after_id=after_id),
    )


@mcp.tool()
def search_messages(
    query: str,
    channel_id: str | None = None,
    limit: int = 50,
    account: str | None = None,
) -> list[dict[str, Any]]:
    """Search locally cached message text, optionally within one channel.

    This is not a Discord-wide search: only messages already fetched by
    `list_messages`, `get_message`, or `get_message_context` are searchable.
    Discord does not expose message search to bot accounts. To find something
    older, page backwards with `list_messages`.
    """
    return _client.get(
        "/messages/search",
        params=_params(account, q=query, channel_id=channel_id, limit=limit),
    )


@mcp.tool()
def get_message(channel_id: str, message_id: str, account: str | None = None) -> dict[str, Any]:
    """Fetch one message by ID live from Discord."""
    return _client.get(
        f"/messages/{_seg(message_id)}",
        params=_params(account, channel_id=channel_id),
    )


@mcp.tool()
def get_message_context(
    channel_id: str,
    message_id: str,
    before: int = 5,
    after: int = 5,
    account: str | None = None,
) -> list[dict[str, Any]]:
    """Return a target message with nearby messages, chronologically.

    Fetched live from Discord in one request. `before` and `after` are each
    capped at 50.
    """
    return _client.get(
        f"/messages/{_seg(message_id)}/context",
        params=_params(account, channel_id=channel_id, before=before, after=after),
    )


@mcp.tool()
def list_guild_members(
    guild_id: str, limit: int = 100, account: str | None = None
) -> list[dict[str, Any]]:
    """Fetch and cache server members so they can be found with `search_users`.

    Discord requires the privileged Server Members intent for bot accounts;
    without it this tool returns an error and you should use numeric user IDs.
    """
    return _client.get(
        f"/guilds/{_seg(guild_id)}/members",
        params=_params(account, limit=limit),
    )


@mcp.tool()
def search_users(query: str, limit: int = 25, account: str | None = None) -> list[dict[str, Any]]:
    """Search known Discord users by username, display name or ID.

    Known users are message authors, DM participants and members previously
    loaded with `list_guild_members` for the same account.
    """
    return _client.get("/users/search", params=_params(account, q=query, limit=limit))


@mcp.tool()
def find_direct_chat(recipient: str, account: str | None = None) -> dict[str, Any]:
    """Open (or reuse) a DM channel with a user ID or known username.

    Returns the channel; pass its `id` to `send_message`. Bots can only DM
    users who share a server with the bot.
    """
    return _client.post("/dm", json={"recipient": recipient}, params=_params(account))


@mcp.tool()
def send_message(
    channel_id: str | None = None,
    recipient: str | None = None,
    content: str = "",
    reply_to: str | None = None,
    mention_everyone: bool = False,
    account: str | None = None,
) -> dict[str, Any]:
    """Send a Discord message to a channel or a user's DM.

    Pass exactly one of `channel_id` or `recipient` (a numeric user ID or a
    known username). `reply_to` is a message ID in the same channel. Mentions
    of users are parsed; @everyone/@here requires `mention_everyone=true`.
    """
    if not content.strip():
        raise ValueError("content is required")
    payload: dict[str, Any] = {**_target(channel_id, recipient), "content": content}
    if reply_to:
        payload["reply_to"] = reply_to
    if mention_everyone:
        payload["mention_everyone"] = True
    return _client.post("/messages", json=payload, params=_params(account))


@mcp.tool()
def send_file(
    channel_id: str | None = None,
    recipient: str | None = None,
    path: str = "",
    content: str = "",
    reply_to: str | None = None,
    account: str | None = None,
) -> dict[str, Any]:
    """Upload a local file to a channel or a user's DM.

    The bridge runs on this machine, so `path` is read from the local
    filesystem. Add `content` for a caption.
    """
    if not path.strip():
        raise ValueError("path is required")
    payload: dict[str, Any] = {**_target(channel_id, recipient), "path": path}
    if content:
        payload["content"] = content
    if reply_to:
        payload["reply_to"] = reply_to
    return _client.post("/files", json=payload, params=_params(account), timeout=600)


@mcp.tool()
def download_attachment(
    channel_id: str, message_id: str, index: int = 0, account: str | None = None
) -> dict[str, Any]:
    """Download one attachment from a message to the bridge's download directory.

    Returns the absolute local path, filename and size. Use `index` when the
    message has several attachments.
    """
    return _client.post(
        "/attachments/download",
        json={"channel_id": channel_id, "message_id": message_id, "index": index},
        params=_params(account),
        timeout=600,
    )


@mcp.tool()
def react(
    channel_id: str, message_id: str, emoji: str, account: str | None = None
) -> dict[str, Any]:
    """Add an emoji reaction to a message.

    Use a unicode emoji (for example "👍") or a custom emoji as `name:id`.
    """
    return _client.post(
        f"/messages/{_seg(channel_id)}/{_seg(message_id)}/react",
        json={"emoji": emoji},
        params=_params(account),
    )


@mcp.tool()
def edit_message(
    channel_id: str, message_id: str, content: str, account: str | None = None
) -> dict[str, Any]:
    """Edit a message sent by the selected account."""
    if not content.strip():
        raise ValueError("content is required")
    return _client.patch(
        f"/messages/{_seg(channel_id)}/{_seg(message_id)}",
        json={"content": content},
        params=_params(account),
    )


@mcp.tool()
def delete_message(channel_id: str, message_id: str, account: str | None = None) -> dict[str, Any]:
    """Delete a message the selected account is allowed to delete."""
    return _client.delete(
        f"/messages/{_seg(channel_id)}/{_seg(message_id)}",
        params=_params(account),
    )
