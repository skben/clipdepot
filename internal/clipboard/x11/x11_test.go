//go:build !windows && !darwin

package x11

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"clipdepot/internal/clipboard"
)

// TestRoundTrip uses the real X server in $DISPLAY (run with CLIPDEPOT_X11_TEST=1).
// It overwrites the current clipboard.
func TestRoundTrip(t *testing.T) {
	if os.Getenv("DISPLAY") == "" || os.Getenv("CLIPDEPOT_X11_TEST") != "1" {
		t.Skip("set CLIPDEPOT_X11_TEST=1 with an X display to run")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	owner, err := New(log)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	watcher, err := New(log)
	if err != nil {
		t.Fatal(err)
	}
	defer watcher.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	events, _ := watcher.Watch(ctx)

	text := "clipdepot x11 test " + time.Now().Format(time.RFC3339Nano) + " àè"
	if err := owner.Write(ctx, clipboard.Item{MIME: "text/plain;charset=utf-8", Data: []byte(text)}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if !strings.Contains(strings.Join(ev.Formats, ","), "UTF8_STRING") {
			t.Errorf("formats: %v", ev.Formats)
		}
	case <-ctx.Done():
		t.Fatal("no change event")
	}
	item, err := watcher.Read(ctx, clipboard.TextMIMEs, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(item.Data) != text {
		t.Fatalf("read %q, want %q", item.Data, text)
	}
	big := strings.Repeat("x", 300_000)
	if err := owner.Write(ctx, clipboard.Item{MIME: "text/plain", Data: []byte(big)}); err == nil {
		t.Error("writes above the X request limit must be refused (INCR serving not implemented)")
	}
	if err := owner.Write(ctx, clipboard.Item{MIME: "text/plain", Data: []byte(big[:5000])}); err != nil {
		t.Fatal(err)
	}
	if _, err := watcher.Read(ctx, clipboard.TextMIMEs, 1000); err != clipboard.ErrTooLarge {
		t.Error("expected ErrTooLarge for maxBytes=1000")
	}
}
