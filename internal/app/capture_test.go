package app

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clipdepot/internal/clipboard/mock"
	"clipdepot/internal/privacy"
	"clipdepot/internal/storage"
)

func setup(t *testing.T, store bool, patterns ...string) (*Capturer, *mock.Provider, *bytes.Buffer) {
	t.Helper()
	s, err := storage.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	pol, err := privacy.NewPolicy([]string{"keepassxc"}, patterns, true, store)
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	m := mock.New()
	c := &Capturer{Store: s, Provider: m, Policy: pol, Dedup: storage.DedupConsecutive, MaxItems: 3, MaxItemBytes: 1024,
		Log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	return c, m, &logs
}

// copyAll feeds clipboard changes one at a time, as the real clipboard would.
func copyAll(t *testing.T, c *Capturer, m *mock.Provider, copies [][]string) {
	t.Helper()
	for _, cp := range copies {
		if err := c.Handle(context.Background(), m.Set(cp[0], cp[1], cp[2:]...)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunLoop(t *testing.T) {
	c, m, _ := setup(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	m.Copy("via watch", "")
	for i := 0; i < 200 && c.Captured() == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if c.Captured() != 1 {
		t.Fatal("event from Watch not captured")
	}
}

func TestCapturePipeline(t *testing.T) {
	c, m, logs := setup(t, false, `^IGNORE`)
	secret := "AKIAIOSFODNN7EXAMPLE"
	copyAll(t, c, m, [][]string{
		{"first clip", ""},
		{"first clip", ""}, // consecutive duplicate
		{"hunter2-from-pm", "", "x-kde-passwordManagerHint"}, // password manager hint
		{"aws " + secret, ""},                                // detected secret
		{"IGNORE me", ""},                                    // excluded pattern
		{"from excluded app", "org.keepassxc.KeePassXC"},     // excluded app
		{"   \n ", ""},                                       // empty
		{strings.Repeat("x", 2000), ""},                      // too large
		{"https://example.com", ""},
	})
	ctx := context.Background()
	clips, total, _ := c.Store.List(ctx, storage.Filter{IncludeSensitive: true})
	if total != 2 {
		for _, cl := range clips {
			t.Logf("stored: %q", cl.Text())
		}
		t.Fatalf("stored %d clips, want 2", total)
	}
	if clips[0].ContentType != "url" || clips[1].Text() != "first clip" {
		t.Fatalf("unexpected clips: %q %q", clips[0].Text(), clips[1].Text())
	}
	// Logs must never contain clip contents.
	for _, s := range []string{"first clip", "hunter2", secret, "IGNORE me", "example.com"} {
		if strings.Contains(logs.String(), s) {
			t.Errorf("log leaked content %q", s)
		}
	}
}

func TestStoreSensitiveFlagged(t *testing.T) {
	c, m, _ := setup(t, true)
	copyAll(t, c, m, [][]string{
		{"token ghp_abcdefghijklmnopqrstuvwxyz0123456789", ""},
		{"password manager item", "", "org.nspasteboard.ConcealedType"}, // hints always skip
	})
	ctx := context.Background()
	all, _, _ := c.Store.List(ctx, storage.Filter{IncludeSensitive: true})
	visible, _, _ := c.Store.List(ctx, storage.Filter{})
	if len(all) != 1 || !all[0].IsSensitive || len(visible) != 0 {
		t.Fatalf("all=%d visible=%d", len(all), len(visible))
	}
}

func TestPauseAndMaxItems(t *testing.T) {
	c, m, _ := setup(t, false)
	c.Pause()
	if err := c.Handle(context.Background(), m.Set("paused clip", "")); err != nil {
		t.Fatal(err)
	}
	c.Resume()
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		if err := c.Handle(context.Background(), m.Set(s, "")); err != nil {
			t.Fatal(err)
		}
	}
	clips, total, _ := c.Store.List(context.Background(), storage.Filter{})
	if total != 3 || clips[0].Text() != "e" {
		t.Fatalf("total %d", total)
	}
}
