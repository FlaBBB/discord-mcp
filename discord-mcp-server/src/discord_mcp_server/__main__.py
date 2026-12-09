"""Console entry point for the Discord MCP server."""

from __future__ import annotations

from .main import mcp


def main() -> None:
    mcp.run(transport="stdio")


if __name__ == "__main__":
    main()
