# clipdepot

**clipdepot remembers everything you copy**, so you can find it again later from the terminal or from an AI agent such as Claude Code or Codex.

- Everything stays on your computer, in a local database. Nothing is sent over the network.
- Passwords and secrets are detected and **not** saved.
- One command to search your history: `clipdepot search "that SQL query"`.

---

## Where it works today

| System | Does it record what you copy? |
|---|---|
| Linux desktop with X11 | ✅ Yes |
| Linux with Wayland (Sway, KDE, Hyprland…) | ✅ Should work, but not tested yet; needs `wl-clipboard` |
| Linux on GNOME Wayland | ❌ No; GNOME does not allow clipboard managers |
| ChromeOS (Linux / Crostini) | ⚠️ Only copies made in **Linux apps**. Copies made in Chrome or other ChromeOS apps don't reach Linux unless a Linux window has focus. |
| macOS (Intel and Apple Silicon) | ✅ Yes; checks the clipboard twice a second |
| Windows | ⏳ Not yet; searching, the CLI and the AI tools work, but nothing is recorded |

---

## 1. What you need

- **Go** (the programming language) to build the tool. Check with:

  ```sh
  go version
  ```

  If you see `command not found`, install Go without admin rights.

  **Linux:**

  ```sh
  curl -LO https://go.dev/dl/$(curl -s 'https://go.dev/VERSION?m=text' | head -1).linux-amd64.tar.gz
  mkdir -p ~/.local && tar -xzf go*.linux-amd64.tar.gz -C ~/.local && rm go*.linux-amd64.tar.gz
  echo 'export PATH=$HOME/.local/go/bin:$HOME/.local/bin:$PATH' >> ~/.bashrc
  source ~/.bashrc
  ```

  **macOS:** with [Homebrew](https://brew.sh) just run `brew install go`. Without Homebrew:

  ```sh
  ARCH=$(uname -m | sed 's/x86_64/amd64/')    # arm64 on Apple Silicon, amd64 on Intel
  curl -LO https://go.dev/dl/$(curl -s 'https://go.dev/VERSION?m=text' | head -1).darwin-$ARCH.tar.gz
  mkdir -p ~/.local && tar -xzf go*.darwin-$ARCH.tar.gz -C ~/.local && rm go*.darwin-$ARCH.tar.gz
  echo 'export PATH=$HOME/.local/go/bin:$HOME/.local/bin:$PATH' >> ~/.zshrc
  source ~/.zshrc
  ```

  Don't use the Linux download on a Mac: `go` would fail with `exec format error`.

  Any Go version from 1.21 on works: if your version is older than the one in `go.mod`, Go downloads the right one by itself.

- **make**, usually already installed. If not: `sudo apt install make` (Linux) or `xcode-select --install` (macOS).
- **Linux on Wayland only (not ChromeOS):** `sudo apt install wl-clipboard`.

## 2. Install

```sh
git clone https://github.com/skben/clipdepot.git
cd clipdepot
make install
clipdepot version     # should print: clipdepot <version>
```

`make install` puts the program in `~/.local/bin/clipdepot` (same on Linux and macOS). If `clipdepot version` says `command not found`, add that folder to your PATH:

```sh
echo 'export PATH=$HOME/.local/bin:$PATH' >> ~/.bashrc && source ~/.bashrc   # Linux
echo 'export PATH=$HOME/.local/bin:$PATH' >> ~/.zshrc && source ~/.zshrc     # macOS
```

## 3. Start recording

The easiest way is to start clipdepot automatically every time you log in (systemd on Linux, a LaunchAgent on macOS):

```sh
clipdepot service install
```

Or start it only for this session:

```sh
clipdepot start
```

Check that it is running:

```sh
clipdepot status      # should say: daemon running, provider x11, wayland or darwin (macOS)
clipdepot doctor      # checks that clipdepot can read your clipboard
```

## 4. Try it

Copy some text in any app (on ChromeOS: any Linux app), then:

```sh
clipdepot list                  # what you copied, newest first
clipdepot search "hello"        # search your history
clipdepot get 3                 # print item number 3
clipdepot copy 3                # put item 3 back in the clipboard, ready to paste
clipdepot latest                # the last thing you copied
```

Other useful commands:

```sh
clipdepot pause                 # stop recording for a while
clipdepot resume                # start recording again
clipdepot delete 3              # delete one item permanently
clipdepot clear                 # delete everything (asks for confirmation)
clipdepot --help                # all commands
```

Add `--json` to any command to get output for scripts, for example `clipdepot latest --json | jq -r .data.content`.

## 5. Use it from Claude Code

Run once:

```sh
claude mcp add --scope user clipdepot -- clipdepot mcp
claude mcp list       # should show: clipdepot ... ✔ Connected
```

Open a **new** Claude Code session and ask things like:

- *"Show me the last 5 things I copied."*
- *"Search my clipboard history for the SQL query I copied earlier."*

The agent can read and search your history. It **cannot** change your clipboard unless you allow it:

```sh
clipdepot config set mcp.allow_clipboard_write true
```

### Codex

Add this to `~/.codex/config.toml`:

```toml
[mcp_servers.clipdepot]
command = "clipdepot"
args = ["mcp"]
```

More details: [docs/agents.md](docs/agents.md).

## Privacy in short

- Things that are **not** saved:
  - passwords from password managers that mark them (KeePassXC, 1Password, Bitwarden…);
  - text that looks like a secret (API keys, tokens, private keys, credit card numbers).
- This detection is a safety net, not a guarantee. A password you copy by hand may look like normal text, so use `clipdepot pause` before handling secrets.
- **Anything an AI agent reads is sent to that AI provider**, as with any other context you give it. To let agents see only recent items: `clipdepot config set mcp.max_age 7d`.
- Old items are deleted after 30 days, and at most 10,000 are kept. Favorites (`clipdepot favorite 3`) are always kept.

All settings: run `clipdepot config init`, then edit `~/.config/clipdepot/config.yaml` (Linux) or `~/Library/Application Support/clipdepot/config.yaml` (macOS). Every option is explained inside the file.

## Troubleshooting

| Problem | What to do |
|---|---|
| `clipdepot start` says *already running* | It is already running, probably as the login service. Check with `clipdepot status`. |
| `clipdepot list` is empty | Run `clipdepot status`. If `captured 0`, nothing reached clipdepot. On ChromeOS, copies made in Chrome are not visible to Linux (see the table at the top). |
| `status` says *not running* | Start it with `clipdepot start`, or read the log: `journalctl --user -u clipdepot` (Linux service) or `daemon.log` in `~/.local/share/clipdepot/` (Linux) or `~/Library/Application Support/clipdepot/` (macOS). |
| *no usable clipboard provider* | On Wayland install `wl-clipboard`. On GNOME Wayland, recording is not possible. |
| `copy` says *daemon not running* | `copy` needs the background service: `clipdepot start`. |
| Claude Code doesn't show the tools | Open a new session, and check `claude mcp list`. |
| `go` says *exec format error* (macOS) | You installed the Linux build of Go. Run `rm -rf ~/.local/go` and install the macOS one (section 1). |
| *command not found: go* (macOS) | The PATH line must be in `~/.zshrc`, not `~/.bashrc`: macOS uses zsh. Add it (section 1), then `source ~/.zshrc`. |
| A copy is missing (macOS) | macOS has no clipboard notifications, so clipdepot checks twice a second: if you copy twice within half a second, only the last copy is kept. Lower `monitor.polling_interval_ms` in the config to check more often. |

## Uninstall

**Linux:**

```sh
clipdepot service uninstall             # stop the login service
claude mcp remove clipdepot --scope user
rm ~/.local/bin/clipdepot
rm -r ~/.local/share/clipdepot ~/.config/clipdepot   # deletes your history and settings
```

**macOS:**

```sh
clipdepot service uninstall             # stop the login service
claude mcp remove clipdepot --scope user
rm ~/.local/bin/clipdepot
rm -r ~/Library/Application\ Support/clipdepot ~/Library/Caches/clipdepot   # deletes your history and settings
```

## More documentation

- [docs/agents.md](docs/agents.md): AI agent integration and the available tools
- [docs/platforms.md](docs/platforms.md): what works on each system, and known limits
- [docs/SPEC.md](docs/SPEC.md): full technical specification (Italian)
- Developers: `make test` runs the tests, `make build` builds into `bin/`.
