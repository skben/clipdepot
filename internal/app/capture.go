// Package app contains the capture pipeline: provider event → privacy → storage.
package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"clipdepot/internal/clipboard"
	"clipdepot/internal/content"
	"clipdepot/internal/privacy"
	"clipdepot/internal/storage"
)

// Capturer records clipboard changes. Logs never include clip content.
type Capturer struct {
	Store        *storage.Store
	Provider     clipboard.Provider
	Policy       *privacy.Policy
	Dedup        string
	MaxItems     int
	MaxItemBytes int
	Log          *slog.Logger

	paused   atomic.Bool
	captured atomic.Int64
	skipped  atomic.Int64
	lastAt   atomic.Int64 // unix nanos
}

// Pause / Resume toggle capturing.
func (c *Capturer) Pause()          { c.paused.Store(true) }
func (c *Capturer) Resume()         { c.paused.Store(false) }
func (c *Capturer) Paused() bool    { return c.paused.Load() }
func (c *Capturer) Captured() int64 { return c.captured.Load() }
func (c *Capturer) Skipped() int64  { return c.skipped.Load() }

// LastCapture returns the time of the last stored clip (zero if none).
func (c *Capturer) LastCapture() time.Time {
	n := c.lastAt.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// Run processes events until ctx is cancelled.
func (c *Capturer) Run(ctx context.Context) error {
	events, err := c.Provider.Watch(ctx)
	if err != nil {
		return err
	}
	for ev := range events {
		if err := c.Handle(ctx, ev); err != nil {
			c.Log.Warn("capture failed", "err", err.Error())
		}
	}
	return ctx.Err()
}

// Handle processes a single clipboard change.
func (c *Capturer) Handle(ctx context.Context, ev clipboard.Event) error {
	if c.paused.Load() {
		return nil
	}
	// Password-manager hints are checked before reading content (SPEC §3.1).
	if hints := privacy.HintsIn(ev.Formats); len(hints) > 0 {
		c.skip("password_manager_hint")
		return nil
	}
	var item clipboard.Item
	var err error
	for attempt, backoff := 0, 100*time.Millisecond; ; attempt++ {
		item, err = c.Provider.Read(ctx, clipboard.TextMIMEs, c.MaxItemBytes)
		if err == nil || errors.Is(err, clipboard.ErrNoData) || errors.Is(err, clipboard.ErrTooLarge) || attempt >= 3 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff *= 2
	}
	switch {
	case errors.Is(err, clipboard.ErrNoData):
		c.skip("unsupported_format")
		return nil
	case errors.Is(err, clipboard.ErrTooLarge):
		c.skip("too_large")
		return nil
	case err != nil:
		return err
	}
	if !utf8.Valid(item.Data) {
		c.skip("not_utf8") // binary formats are a Phase 4 extension
		return nil
	}
	text := string(item.Data)
	if strings.TrimSpace(text) == "" {
		c.skip("empty")
		return nil
	}
	d := c.Policy.Evaluate(text, ev.Source)
	if !d.Store {
		c.skip(d.Reason)
		return nil
	}
	hint := ""
	if d.Sensitive {
		hint = d.Reason
	}
	id, created, err := c.Store.Insert(ctx, storage.NewClip{
		Content: item.Data, Text: &text, ContentType: content.Classify(text), MIME: item.MIME,
		Hash: content.Hash(item.Data), SourceApp: ev.Source, SourceHint: hint, Sensitive: d.Sensitive, At: ev.At,
	}, c.Dedup)
	if err != nil {
		return err
	}
	c.captured.Add(1)
	c.lastAt.Store(time.Now().UnixNano())
	c.Log.Debug("clip stored", "id", id, "new", created, "bytes", len(item.Data), "sensitive", d.Sensitive)
	if created && c.MaxItems > 0 {
		if _, err := c.Store.Prune(ctx, c.MaxItems, 0); err != nil {
			c.Log.Warn("prune failed", "err", err.Error())
		}
	}
	return nil
}

func (c *Capturer) skip(reason string) {
	c.skipped.Add(1)
	c.Log.Debug("clip skipped", "reason", reason)
}
