// Package mock is an in-memory clipboard provider for tests.
package mock

import (
	"context"
	"sync"
	"time"

	"clipdepot/internal/clipboard"
)

// Provider is a scriptable clipboard.
type Provider struct {
	mu      sync.Mutex
	current clipboard.Item
	formats []string
	events  chan clipboard.Event
	written []clipboard.Item
}

// New returns an empty mock clipboard.
func New() *Provider { return &Provider{events: make(chan clipboard.Event, 64)} }

func (p *Provider) Name() string { return "mock" }

func (p *Provider) Capabilities() clipboard.Capabilities {
	return clipboard.Capabilities{Events: true, Write: true, Formats: []string{"text/plain;charset=utf-8"}}
}

// Set replaces the clipboard content without emitting an event and returns the event
// an external copy would produce.
func (p *Provider) Set(text string, source string, extraFormats ...string) clipboard.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = clipboard.Item{MIME: "text/plain;charset=utf-8", Data: []byte(text)}
	p.formats = append([]string{"text/plain;charset=utf-8"}, extraFormats...)
	return clipboard.Event{Formats: append([]string(nil), p.formats...), Source: source, At: time.Now()}
}

// Copy simulates an external application copying text, with optional extra formats (e.g. hints).
func (p *Provider) Copy(text string, source string, extraFormats ...string) {
	p.events <- p.Set(text, source, extraFormats...)
}

func (p *Provider) Watch(ctx context.Context) (<-chan clipboard.Event, error) {
	out := make(chan clipboard.Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-p.events:
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (p *Provider) Read(_ context.Context, _ []string, maxBytes int) (clipboard.Item, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current.Data == nil {
		return clipboard.Item{}, clipboard.ErrNoData
	}
	if maxBytes > 0 && len(p.current.Data) > maxBytes {
		return clipboard.Item{}, clipboard.ErrTooLarge
	}
	return clipboard.Item{MIME: p.current.MIME, Data: append([]byte(nil), p.current.Data...)}, nil
}

func (p *Provider) Write(_ context.Context, item clipboard.Item) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = item
	p.written = append(p.written, item)
	return nil
}

// Written returns items written through Write.
func (p *Provider) Written() []clipboard.Item {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]clipboard.Item(nil), p.written...)
}

func (p *Provider) Close() error { return nil }
