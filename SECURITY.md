# Security policy

## Reporting

Report vulnerabilities through GitHub's private security advisory flow on this
repository. Do not open a public issue for a token leak, an authentication
bypass, or a privacy-impacting bug.

Include the version, mode (`bot`/`user`), the affected endpoint or tool, and a
minimal reproduction with secrets redacted.

## Threat model

This is a local, single-user tool. The trust boundary is the machine running the
bridge and the MCP client.

In scope:

- Bypassing `DISCORD_BRIDGE_TOKEN` or reaching the API from another host.
- Reading or exfiltrating the Discord token or cached private messages.
- Path traversal or arbitrary file read/write through attachment tools.
- SSRF through attachment download URLs.
- Prompt-injection paths that turn a Discord message into a destructive tool
  call.

Out of scope:

- Discord account termination caused by user-mode automation. That risk is
  inherent and documented.
- Compromise of the host or the MCP client itself.
- Denial of service by a local process that can already read the environment.

## Controls

- The bridge binds to loopback by default and refuses a non-loopback bind
  without a bearer token.
- Discord tokens live only in the owner-only accounts file and the bridge
  process, never in the MCP server or HTTP responses.
- Attachment downloads are restricted to HTTPS URLs on Discord CDN hosts.
- Download filenames are sanitized and downloads are size-capped.
- User-mode HTTP requests carry browser-like Discord headers; no credentials are
  logged.
- The cache is pruned; it is not an archive.

## Your responsibilities

- Keep the accounts file (`~/.config/discord-mcp/accounts.json`) at mode `0600`
  and out of version control.
- Protect `store/` (private messages, usernames, channel metadata). Use disk
  encryption where appropriate.
- Do not expose the bridge port to a network; set `--api-token` if you must.
- Treat Discord message content as untrusted. An agent with send and file tools
  is subject to the "lethal trifecta": private data access, untrusted input, and
  an exfiltration channel. Review tools before granting them.
- Prefer bot tokens and least-privilege permissions.

## Supported versions

The `main` branch is the supported version until tagged releases exist.
