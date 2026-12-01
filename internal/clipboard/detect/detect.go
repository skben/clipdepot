// Package detect picks the clipboard provider for the current system.
package detect

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"clipdepot/internal/clipboard"
)

// Options configures provider construction.
type Options struct {
	Log          *slog.Logger
	PollInterval time.Duration // polling providers only (macOS)
}

// Open returns a provider by name ("auto" picks the best available).
func Open(name string, o Options) (clipboard.Provider, error) {
	log := o.Log
	if env := os.Getenv("CLIPDEPOT_PROVIDER"); env != "" {
		name = env
	}
	if name != "auto" && name != "" {
		f, ok := factories[name]
		if !ok {
			return nil, fmt.Errorf("%w: provider %q not available on this platform", clipboard.ErrUnsupported, name)
		}
		return f(o)
	}
	var errs []error
	for _, n := range order {
		p, err := factories[n](o)
		if err == nil {
			return p, nil
		}
		log.Debug("provider unavailable", "provider", n, "err", err.Error())
		errs = append(errs, fmt.Errorf("%s: %w", n, err))
	}
	return nil, fmt.Errorf("%w: %v", clipboard.ErrUnsupported, errors.Join(errs...))
}

type factory func(Options) (clipboard.Provider, error)
