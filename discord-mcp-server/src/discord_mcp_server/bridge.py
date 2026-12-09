"""HTTP client for the local discord-bridge daemon."""

from __future__ import annotations

import os
from typing import Any

import httpx

DEFAULT_BRIDGE_URL = "http://127.0.0.1:8765/api"


class BridgeError(RuntimeError):
    """The bridge is unreachable or rejected the request."""


class BridgeClient:
    """Small, dependency-light client for the bridge's local JSON API."""

    def __init__(
        self,
        base_url: str | None = None,
        token: str | None = None,
        timeout: float = 60.0,
        transport: httpx.BaseTransport | None = None,
    ) -> None:
        self.base_url = (base_url or os.getenv("DISCORD_BRIDGE_URL") or DEFAULT_BRIDGE_URL).rstrip(
            "/"
        )
        self.token = token if token is not None else os.getenv("DISCORD_BRIDGE_TOKEN", "")
        self.timeout = timeout
        self._client = httpx.Client(timeout=timeout, transport=transport)

    def close(self) -> None:
        self._client.close()

    def request(
        self,
        method: str,
        path: str,
        *,
        params: dict[str, Any] | None = None,
        json: Any = None,
        timeout: float | None = None,
    ) -> Any:
        headers: dict[str, str] = {}
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"

        try:
            response = self._client.request(
                method,
                f"{self.base_url}{path}",
                params=params,
                json=json,
                headers=headers,
                timeout=timeout or self.timeout,
            )
        except httpx.ConnectError as exc:
            raise BridgeError(
                f"cannot reach discord-bridge at {self.base_url}; "
                "start it with `make run` or the systemd unit"
            ) from exc
        except httpx.TimeoutException as exc:
            raise BridgeError(
                f"discord-bridge did not answer within {timeout or self.timeout:.0f}s"
            ) from exc
        except httpx.HTTPError as exc:
            raise BridgeError(f"discord-bridge request failed: {exc}") from exc

        if response.is_error:
            raise BridgeError(
                f"discord-bridge returned HTTP {response.status_code}: {_error_message(response)}"
            )
        if response.status_code == 204 or not response.content:
            return None
        try:
            return response.json()
        except ValueError as exc:
            raise BridgeError("discord-bridge returned invalid JSON") from exc

    def get(self, path: str, *, params: dict[str, Any] | None = None) -> Any:
        return self.request("GET", path, params=params)

    def post(
        self,
        path: str,
        *,
        json: Any = None,
        params: dict[str, Any] | None = None,
        timeout: float | None = None,
    ) -> Any:
        return self.request("POST", path, json=json, params=params, timeout=timeout)

    def patch(self, path: str, *, json: Any = None, params: dict[str, Any] | None = None) -> Any:
        return self.request("PATCH", path, json=json, params=params)

    def delete(self, path: str, *, params: dict[str, Any] | None = None) -> Any:
        return self.request("DELETE", path, params=params)


def _error_message(response: httpx.Response) -> str:
    try:
        payload = response.json()
    except ValueError:
        text = response.text.strip()
        return text[:300] if text else response.reason_phrase
    if isinstance(payload, dict) and isinstance(payload.get("error"), str):
        return payload["error"]
    return response.text[:300]
