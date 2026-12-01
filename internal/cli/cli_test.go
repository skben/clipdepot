package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clipdepot/internal/clipboard/mock"
	"clipdepot/internal/config"
	"clipdepot/internal/daemon"
	"clipdepot/internal/output"
	"clipdepot/internal/paths"
)

func env(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cdcli") // short path: Unix socket limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("HOME", dir) // macOS paths live under ~/Library and ignore XDG_*
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "d"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "c"))
	t.Setenv("CLIPDEPOT_RUNTIME_DIR", filepath.Join(dir, "r"))
	return dir
}

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Execute(args, strings.NewReader(""), &out, &errb)
	return out.String(), errb.String(), code
}

func startDaemon(t *testing.T) *mock.Provider {
	t.Helper()
	m := mock.New()
	cfg := config.Default()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{Config: cfg, Version: "test", Provider: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	}()
	t.Cleanup(func() { cancel(); <-done })
	for i := 0; i < 100; i++ {
		if _, _, code := run(t, "status"); code == 0 {
			return m
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("daemon did not start")
	return nil
}

func waitItems(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < 100; i++ {
		out, _, _ := run(t, "list", "--json")
		var env struct{ Data ListJSON }
		json.Unmarshal([]byte(out), &env)
		if env.Data.Total == n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected %d items", n)
}

func TestEndToEndWithDaemon(t *testing.T) {
	env(t)
	if _, _, code := run(t, "status"); code != output.ExitDaemonDown {
		t.Fatalf("status without daemon: exit %d", code)
	}
	if _, _, code := run(t, "copy", "1"); code != output.ExitDaemonDown {
		t.Fatalf("copy without daemon: exit %d", code)
	}
	m := startDaemon(t)
	m.Copy("SELECT * FROM users;", "")
	waitItems(t, 1)
	m.Copy("database migration plan", "")
	waitItems(t, 2)
	m.Copy("AKIAIOSFODNN7EXAMPLE", "") // secret: never stored
	m.Copy("https://example.com", "")
	waitItems(t, 3)

	out, _, code := run(t, "list", "--json")
	var list struct {
		SchemaVersion int `json:"schema_version"`
		Data          ListJSON
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil || code != 0 || list.SchemaVersion != 1 {
		t.Fatalf("list json: %v %d %s", err, code, out)
	}
	if list.Data.Items[0].ContentType != "url" || list.Data.Items[2].ContentType != "code" {
		t.Fatalf("order/types: %+v", list.Data.Items)
	}
	if strings.Contains(out, "AKIA") {
		t.Fatal("secret stored")
	}

	out, _, _ = run(t, "search", "migr", "--json")
	if !strings.Contains(out, "database migration plan") || !strings.Contains(out, `"total":1`) {
		t.Fatalf("search: %s", out)
	}
	if out, _, _ := run(t, "latest", "--format", "text"); out != "https://example.com" {
		t.Fatalf("latest text: %q", out)
	}
	if out, _, _ := run(t, "get", "1", "--raw"); out != "SELECT * FROM users;" {
		t.Fatalf("get raw: %q", out)
	}

	// copy goes through the daemon and moves the clip to the top
	if _, e, code := run(t, "copy", "1"); code != 0 {
		t.Fatalf("copy: %d %s", code, e)
	}
	if w := m.Written(); len(w) != 1 || string(w[0].Data) != "SELECT * FROM users;" {
		t.Fatalf("written: %v", w)
	}
	if out, _, _ := run(t, "latest", "--json"); !strings.Contains(out, `"id":1`) {
		t.Fatalf("copied clip not on top: %s", out)
	}

	if _, _, code := run(t, "favorite", "2"); code != 0 {
		t.Fatal("favorite")
	}
	if _, _, code := run(t, "pause"); code != 0 {
		t.Fatal("pause")
	}
	m.Copy("while paused", "")
	time.Sleep(50 * time.Millisecond)
	if _, _, code := run(t, "resume"); code != 0 {
		t.Fatal("resume")
	}
	if out, _, _ := run(t, "search", "paused"); strings.Contains(out, "while paused") {
		t.Fatal("captured while paused")
	}

	if out, _, code := run(t, "delete", "3", "--json"); code != 0 || !strings.Contains(out, `"count":1`) {
		t.Fatalf("delete: %d %s", code, out)
	}
	if _, e, code := run(t, "get", "3", "--json"); code != output.ExitNotFound || !strings.Contains(e, `"code":"not_found"`) {
		t.Fatalf("get deleted: %d %s", code, e)
	}
	if _, _, code := run(t, "clear"); code != output.ExitUsage {
		t.Fatalf("clear without --force on non-tty: %d", code)
	}
	if out, _, code := run(t, "clear", "--force", "--json"); code != 0 || !strings.Contains(out, `"count":1`) {
		t.Fatalf("clear: %d %s", code, out) // favorite (id 2) kept
	}
	if out, _, _ := run(t, "stats", "--json"); !strings.Contains(out, `"items":1`) || !strings.Contains(out, `"favorites":1`) {
		t.Fatalf("stats: %s", out)
	}
}

func TestDirectWritesAndErrors(t *testing.T) {
	env(t)
	if _, e, code := run(t, "get", "abc"); code != output.ExitUsage {
		t.Fatalf("bad id: %d %s", code, e)
	}
	if _, _, code := run(t, "get", "7"); code != output.ExitNotFound {
		t.Fatalf("missing: %d", code)
	}
	if _, _, code := run(t, "list", "--type", "nope"); code != output.ExitUsage {
		t.Fatalf("bad type: %d", code)
	}
	if _, _, code := run(t, "nosuchcmd"); code != output.ExitUsage {
		t.Fatalf("unknown command: %d", code)
	}
	if _, _, code := run(t, "favorite", "1"); code != output.ExitNotFound {
		t.Fatalf("favorite missing without daemon: %d", code)
	}
	cfgPath, err := paths.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(cfgPath), 0o700)
	os.WriteFile(cfgPath, []byte("storage:\n  max_items: -1\n"), 0o600)
	if _, e, code := run(t, "list", "--json"); code != output.ExitInvalidConfig || !strings.Contains(e, "invalid_config") {
		t.Fatalf("invalid config: %d %s", code, e)
	}
	os.Remove(cfgPath)
	if out, _, code := run(t, "config", "init"); code != 0 || !strings.Contains(out, "config.yaml") {
		t.Fatalf("config init: %d", code)
	}
	if _, _, code := run(t, "config", "set", "mcp.allow_clipboard_write", "true"); code != 0 {
		t.Fatal("config set")
	}
	if out, _, _ := run(t, "config", "show", "--json"); !strings.Contains(out, `"allow_clipboard_write":true`) {
		t.Fatalf("config show: %s", out)
	}
	if out, _, code := run(t, "version", "--json"); code != 0 || !strings.Contains(out, `"json_schema_version":1`) {
		t.Fatalf("version: %s", out)
	}
}
