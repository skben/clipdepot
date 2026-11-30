// Package detect picks the clipboard provider for the current system.
package detect

import (
	"errors"
	"fmt"
	"log/slog"
	"os"

	"clipdepot/internal/clipboard"
)

// Open returns a provider by name ("auto" picks the best available).
func Open(name string, log *slog.Logger) (clipboard.Provider, error) {
	if env := os.Getenv("CLIPDEPOT_PROVIDER"); env != "" {
		name = env
	}
	if name != "auto" && name != "" {
		f, ok := factories[name]
		if !ok {
			return nil, fmt.Errorf("%w: provider %q not available on this platform", clipboard.ErrUnsupported, name)
		}
		return f(log)
	}
	var errs []error
	for _, n := range order {
		p, err := factories[n](log)
		if err == nil {
			return p, nil
		}
		log.Debug("provider unavailable", "provider", n, "err", err.Error())
		errs = append(errs, fmt.Errorf("%s: %w", n, err))
	}
	return nil, fmt.Errorf("%w: %v", clipboard.ErrUnsupported, errors.Join(errs...))
}

type factory func(*slog.Logger) (clipboard.Provider, error)
