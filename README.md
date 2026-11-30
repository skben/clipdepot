# clipdepot

Local clipboard history for the terminal and for AI agents (Claude Code, Codex, any MCP client).

- Records the clipboard in a local SQLite database with full-text search (FTS5).
- CLI with stable JSON output (`--json`, schema v1), ready for `jq`.
- MCP server on stdio (`clipdepot mcp`): agents query the history without touching the system clipboard.
- Privacy by default: password-manager hints honored, secrets detected and not stored, nothing sent over the network, logs never contain clip content.
- Pure Go (`CGO_ENABLED=0`), single binary.

> Status: **v0.1, Linux**. X11 and ChromeOS Crostini have been verified. Wayland data-control is implemented but not verified yet. macOS and Windows: CLI and MCP work, the clipboard monitor is not implemented (see [docs/platforms.md](docs/platforms.md)).

## Install

```sh
make install            # builds and copies to ~/.local/bin/clipdepot
# or
CGO_ENABLED=0 go build -o ~/.local/bin/clipdepot ./cmd/clipdepot
```

Wayland compositors other than ChromeOS also need `wl-clipboard` (`sudo apt install wl-clipboard`).

## Quick start

```sh
clipdepot start                 # start the daemon (or: clipdepot service install, to start at login)
clipdepot status
# ...copy some text anywhere...
clipdepot list                  # newest first
clipdepot search "migration"    # words match as prefixes, "quoted phrase" exactly
clipdepot get 42                # print a clip
clipdepot copy 42               # put it back in the clipboard
clipdepot latest --json | jq -r .data.content
```

| Command | What it does |
|---|---|
| `start [-f]` / `stop` / `status` | daemon lifecycle (`-f` = foreground, logs to stderr) |
| `pause` / `resume` | temporarily stop recording |
| `list` / `search <q>` | `--limit --offset --type --since 2h\|7d\|2026-11-01 --favorites --json` |
| `get <id>` / `latest` | `--format text\|json`, `--raw` |
| `copy <id>` | restore into the clipboard (needs the daemon) |
| `delete <id>...` / `clear [--force] [--include-favorites]` | permanent deletion (secure_delete + FTS optimize + WAL truncate) |
| `favorite <id> [--remove]` | favorites survive retention and `clear` |
| `stats` | counts, size, types, first/last |
| `config path\|show\|init\|set k v\|validate` | configuration |
| `service install\|uninstall` | systemd user service (Linux) |
| `doctor [--show]` | check which clipboard provider works |
| `mcp` | MCP server on stdio |

Exit codes: 0 ok, 1 error, 2 usage, 3 not found, 4 daemon not running, 5 unsupported platform, 6 invalid config. With `--json`, errors go to stderr as `{"schema_version":1,"error":{"code":…,"message":…}}`.

## AI agents

```sh
claude mcp add --scope user clipdepot -- clipdepot mcp
```

Codex setup and verification steps are in [docs/agents.md](docs/agents.md).

Agents get the tools `clipboard_list`, `clipboard_search`, `clipboard_get`, `clipboard_latest` and `clipboard_stats`. `clipboard_copy` is off by default; enable it with `clipdepot config set mcp.allow_clipboard_write true`.

**Note:** whatever an agent reads through MCP is sent to that agent's LLM provider. You can limit what agents see with `mcp.max_age` (e.g. `7d`) and `mcp.allowed_types`. Secrets are never exposed via MCP. Every call is recorded in `mcp-audit.log`, without content.

## Configuration

`clipdepot config init` writes `~/.config/clipdepot/config.yaml` with every option documented (see [internal/config/config.go](internal/config/config.go) `Example`). Important ones:

- `storage.max_items` (10000), `storage.retention_days` (30), `storage.max_item_bytes` (2 MiB)
- `privacy.exclude_patterns`, `privacy.exclude_apps`, `privacy.detect_sensitive` (true), `privacy.store_sensitive` (false)
- `mcp.allow_clipboard_write` (false), `mcp.preview_chars` (200), `mcp.max_age`, `mcp.allowed_types`

Files (Linux):
- database: `~/.local/share/clipdepot/clipdepot.db` (0600)
- daemon log: `~/.local/share/clipdepot/daemon.log`
- socket: `$XDG_RUNTIME_DIR/clipdepot/clipdepot.sock`

## Privacy limits

Automatic secret detection is a safety net, not a guarantee: a short password typed by hand looks like normal text. Prefer password managers that set clipboard hints (KeePassXC, 1Password, Bitwarden…), add `exclude_patterns`, or `clipdepot pause` before handling secrets. The database is not encrypted at rest; use disk encryption.

## Development

```sh
make test          # go test ./...
make test-x11      # also runs the real X11 round-trip test (overwrites your clipboard)
make build
```

Design documents: [docs/SPEC.md](docs/SPEC.md) (spec v1.1) and [docs/studio-di-fattibilita.md](docs/studio-di-fattibilita.md).
