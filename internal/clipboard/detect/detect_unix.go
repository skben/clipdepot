//go:build !windows && !darwin

package detect

import (
	"log/slog"
	"os"

	"clipdepot/internal/clipboard"
	"clipdepot/internal/clipboard/wayland"
	"clipdepot/internal/clipboard/x11"
)

var factories = map[string]factory{
	"wayland": func(l *slog.Logger) (clipboard.Provider, error) {
		if os.Getenv("WAYLAND_DISPLAY") == "" {
			return nil, clipboard.ErrUnsupported
		}
		return wayland.New(l)
	},
	"x11": func(l *slog.Logger) (clipboard.Provider, error) {
		if os.Getenv("DISPLAY") == "" {
			return nil, clipboard.ErrUnsupported
		}
		p, err := x11.New(l)
		if err == nil && os.Getenv("WAYLAND_DISPLAY") != "" {
			l.Warn("using X11 provider on a Wayland session: only XWayland clipboard changes are visible unless the compositor syncs them (e.g. ChromeOS Crostini)")
		}
		return p, err
	},
}

// Wayland with data-control first, then X11 / XWayland.
var order = []string{"wayland", "x11"}
