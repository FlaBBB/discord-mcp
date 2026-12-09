from __future__ import annotations

import httpx
import pytest

from discord_mcp_server.bridge import BridgeClient, BridgeError


def test_request_builds_url_and_auth_header() -> None:
    seen: dict[str, str] = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["url"] = str(request.url)
        seen["auth"] = request.headers.get("authorization", "")
        return httpx.Response(200, json=[])

    client = BridgeClient(
        base_url="http://bridge.test/api",
        token="secret",
        transport=httpx.MockTransport(handler),
    )
    try:
        assert client.get("/channels", params={"guild_id": "42"}) == []
    finally:
        client.close()

    assert seen["url"] == "http://bridge.test/api/channels?guild_id=42"
    assert seen["auth"] == "Bearer secret"


def test_error_response_is_surfaced() -> None:
    def handler(_: httpx.Request) -> httpx.Response:
        return httpx.Response(400, json={"error": "content is required"})

    client = BridgeClient(
        base_url="http://bridge.test/api",
        token="",
        transport=httpx.MockTransport(handler),
    )
    try:
        with pytest.raises(BridgeError, match="content is required"):
            client.post("/messages", json={})
    finally:
        client.close()


def test_connection_failure_mentions_bridge() -> None:
    def handler(_: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("connection refused")

    client = BridgeClient(
        base_url="http://bridge.test/api",
        token="",
        transport=httpx.MockTransport(handler),
    )
    try:
        with pytest.raises(BridgeError, match="discord-bridge"):
            client.get("/account")
    finally:
        client.close()


def test_send_message_requires_exactly_one_target() -> None:
    from discord_mcp_server.main import send_message

    with pytest.raises(ValueError, match="exactly one"):
        send_message(content="hello")
    with pytest.raises(ValueError, match="exactly one"):
        send_message(channel_id="1", recipient="2", content="hello")
    with pytest.raises(ValueError, match="content"):
        send_message(channel_id="1", content="  ")


def test_account_is_forwarded(monkeypatch) -> None:
    seen: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        query = request.url.query
        seen.append(query.decode() if isinstance(query, bytes) else str(query))
        return httpx.Response(200, json=[])

    from discord_mcp_server import main

    client = BridgeClient(
        base_url="http://bridge.test/api",
        token="",
        transport=httpx.MockTransport(handler),
    )
    monkeypatch.setattr(main, "_client", client)
    try:
        assert main.list_guilds(account="work") == []
        assert main.list_accounts() == []
    finally:
        client.close()

    assert "account=work" in seen[0]
