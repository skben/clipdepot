# Platform support

A platform is listed as "verified" only after real testing. Update the table whenever you check another platform.

| Platform | Provider | Status | Verified |
|---|---|---|---|
| ChromeOS Crostini (Debian 13, sommelier, XWayland `:0`) | `x11` | **Partial** | 2026-11-29: copies between Linux apps are captured and restored. 2026-11-30: copies made in Chrome/ChromeOS apps are **not** captured; sommelier has no data-control protocol and ChromeOS sends the clipboard to Linux only when a Linux window has focus |
| Linux X11 | `x11` (XFixes, pure Go) | Implemented; same code path as Crostini | via XWayland only |
| Linux Wayland with data-control (Sway/wlroots, KDE Plasma 6, Hyprland, COSMIC) | `wayland` (`wl-paste --watch`, `wl-copy`) | Implemented, **not verified** | — |
| Linux Wayland GNOME (Mutter) | — | **Not supported**: no data-control protocol; `x11` sees only XWayland apps | — |
| macOS | — | Monitor not implemented (Phase 3); CLI, search and MCP work | — |
| Windows | — | Monitor not implemented (Phase 3); CLI, search and MCP work | — |

Auto-detection order:
1. `CLIPDEPOT_PROVIDER` / `monitor.provider`;
2. `wayland`, if `WAYLAND_DISPLAY` is set, `wl-paste` is installed and `--watch` starts;
3. `x11`, if `DISPLAY` is set.

Run `clipdepot doctor` to see which provider is chosen.

## Known limitations

- **Crostini:** sommelier only implements `wl_data_device`, which the ChromeOS compositor delivers to the *focused* client. A copy made in Chrome reaches the Linux X11 clipboard (and clipdepot) only after a Linux GUI window gets focus. The ChromeOS Terminal app is not a Linux window. Capturing ChromeOS copies directly needs a bridge from the ChromeOS side, such as a Chrome extension posting to the daemon (not implemented).
- **X11:**
  - `copy` serves at most about 256 KiB (the X request size limit, since INCR serving is not implemented). Reading larger clips works through INCR, up to `max_item_bytes`.
  - The PRIMARY selection is not recorded.
  - `source_application` is not yet filled in, so `exclude_apps` has no effect for now.
- **Wayland:**
  - `source_application` is never available (the protocol does not expose it).
  - `copy` delegates to `wl-copy`, which forks its own process to serve the selection.
- **Text only:** images, HTML and binary formats are skipped (Phase 4).
- **Unix socket:** the path must be shorter than about 104 bytes. Set `CLIPDEPOT_RUNTIME_DIR` if `$XDG_RUNTIME_DIR` is unusually long.
