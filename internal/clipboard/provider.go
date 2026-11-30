// Package clipboard defines the platform abstraction for reading, watching and writing the clipboard.
package clipboard

import (
	"context"
	"errors"
	"time"
)

// Capabilities describes what a provider can do on this system.
type Capabilities struct {
	Events    bool     `json:"events"`     // native change notifications (false = polling)
	SourceApp bool     `json:"source_app"` // source_application is reliable
	Write     bool     `json:"write"`
	Primary   bool     `json:"primary"`
	Formats   []string `json:"formats"` // MIME types it can read
}

// Event signals a clipboard change.
type Event struct {
	Formats []string // formats offered by the owner (MIME / X11 targets / UTIs)
	Source  string   // source application, if known
	At      time.Time
}

// Item is clipboard content.
type Item struct {
	MIME string
	Data []byte
}

// Text MIME preferences used when reading text.
var TextMIMEs = []string{"text/plain;charset=utf-8", "text/plain", "UTF8_STRING", "STRING", "TEXT"}

// Errors returned by providers.
var (
	ErrUnsupported = errors.New("clipboard provider not supported on this system")
	ErrNoData      = errors.New("clipboard has no data in a supported format")
	ErrTooLarge    = errors.New("clipboard content exceeds max_item_bytes")
)

// Provider is implemented per platform.
type Provider interface {
	Name() string
	Capabilities() Capabilities
	// Watch delivers an Event for every external clipboard change until ctx is done.
	Watch(ctx context.Context) (<-chan Event, error)
	// Read returns the current content in the first available preferred MIME type.
	Read(ctx context.Context, preferred []string, maxBytes int) (Item, error)
	// Write takes clipboard ownership. On X11/Wayland the calling process must stay alive to serve it.
	Write(ctx context.Context, item Item) error
	Close() error
}
