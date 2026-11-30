# Integrating clipdepot with AI agents

`clipdepot mcp` is an MCP server over stdio. It reads the database directly, so it also works while the daemon is stopped. Only `clipboard_copy` needs the daemon.

## Tools

| Tool | Arguments | Notes |
|---|---|---|
| `clipboard_list` | `limit`, `offset`, `content_type`, `since` | previews truncated to `mcp.preview_chars` |
| `clipboard_search` | `query` (required), `limit`, `offset`, `content_type`, `since` | FTS5; words match as prefixes, `"quoted phrase"` exactly |
| `clipboard_get` | `id` (required) | full content |
| `clipboard_latest` | — | full content of the most recent clip |
| `clipboard_stats` | — | counts, size, types, dates |
| `clipboard_copy` | `id` (required) | **only if** `mcp.allow_clipboard_write: true`; marked destructive |

Every result is `{"schema_version":1,"untrusted_content":true,"data":…}`. Clips flagged as sensitive are never returned. `mcp.max_age` and `mcp.allowed_types` restrict everything an agent can see.

## Claude Code

```sh
claude mcp add --scope user clipdepot -- clipdepot mcp
claude mcp list            # → clipdepot: clipdepot mcp - ✔ Connected
```

Inside a session, `/mcp` shows the server and its tools. Per-project alternative, in `.mcp.json`:

```json
{ "mcpServers": { "clipdepot": { "command": "clipdepot", "args": ["mcp"] } } }
```

If `clipdepot` is not on the `PATH` that Claude Code sees, use the absolute path (e.g. `/home/you/.local/bin/clipdepot`).

**Verification:** on 2026-11-29 the server was registered with `claude mcp add --scope user`, and `claude mcp list` reported `✔ Connected` (Claude Code on Debian 13 / ChromeOS Crostini).

## Codex

`~/.codex/config.toml`:

```toml
[mcp_servers.clipdepot]
command = "clipdepot"
args = ["mcp"]
```

or `codex mcp add clipdepot -- clipdepot mcp`. Check it with `codex mcp list`, then in a session ask: "use clipboard_latest".

**Verification:** not done yet, because Codex is not installed on the development machine. Record the date and Codex version here once you have checked it.

## Manual acceptance check (SPEC §14, criteria 10–11)

1. `clipdepot start`, then copy the text `clipdepot acceptance check` from any application.
2. In the agent, ask: *"Search my clipboard history for 'acceptance' and show me the full clip."*
3. Expected: the agent calls `clipboard_search` and then `clipboard_get`, and shows the text.
4. Copy a fake key such as `AKIAIOSFODNN7EXAMPLE`. Neither `clipdepot list` nor the agent may show it.
5. `tail ~/.local/share/clipdepot/mcp-audit.log`: the calls are listed, without content.

## Smoke test without an agent

```sh
(printf '%s\n' \
 '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}' \
 '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
 '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'; sleep 1) | clipdepot mcp
```
