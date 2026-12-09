# Contributing

Thanks for taking a look. Keep changes small, boring and testable.

## Setup

```bash
git clone https://github.com/FlaBBB/discord-mcp.git
cd discord-mcp
make build
cd discord-mcp-server && uv sync
```

The bridge tests use temporary databases and do not contact Discord. Python
tests use `httpx.MockTransport`.

## Checks

Run before opening a pull request:

```bash
make test
make lint
```

`make lint` runs `gofmt`, `go vet`, `ruff check` and `ruff format --check`.

## Scope

In scope:

- REST fetch/send tools, DM handling, attachments, bounded cache behavior.
- Bot and user token transports.
- Error messages that help an agent recover.

Out of scope for now:

- Gateway connections, event subscriptions, realtime mirrors.
- Voice, automod, slash commands, server administration.
- Discord-wide message search (the API does not expose it to bots).

## Style

- Go: standard library first, `log/slog`, small internal packages, no CGO.
- Python: standard typing, `httpx`, no Discord SDK, no global state beyond the
  client.
- Comments explain invariants and trade-offs, not line-by-line behavior.
- Tool docstrings are user-facing: state what is live, what is cached, and any
  hard limits.

## Tests

- Cache behavior belongs in `discord-bridge/internal/store/store_test.go`.
- Pure conversion/validation helpers belong in
  `discord-bridge/internal/bridge/*_test.go`.
- Configuration parsing belongs in `internal/config/config_test.go`.
- Python tests cover request construction, error mapping and input validation.
- New behavior needs a test only if it can fail in a consumer-visible way.
  Avoid tests that assert wiring or source text.

## Secrets and data

- Never commit the accounts file, tokens, database files, downloads, or real message dumps.
- Redact IDs and message content from bug reports when they are private.
- User-mode changes get extra scrutiny: they must not add background polling or
  event subscriptions.
- Account-management changes must not print tokens or write them outside the
  owner-only accounts file.

## Commits and pull requests

- One logical change per commit; imperative subject.
- Describe the user-visible effect and the verification you ran.
- Note any new environment variables or limits in the README and docs.

By contributing you agree that your changes are licensed under the MIT license.
