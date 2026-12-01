//go:build darwin

package detect

import (
	"clipdepot/internal/clipboard"
	"clipdepot/internal/clipboard/darwin"
)

var factories = map[string]factory{
	"darwin": func(o Options) (clipboard.Provider, error) { return darwin.New(o.Log, o.PollInterval) },
}

var order = []string{"darwin"}
