package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clipdepot/internal/config"
	"clipdepot/internal/content"
	"clipdepot/internal/storage"
)

func connect(t *testing.T, cfg config.Config) (*mcp.ClientSession, *storage.Store) {
	t.Helper()
	s, err := storage.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	srv, h, err := New(cfg, s, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs, s
}

func put(t *testing.T, s *storage.Store, text string, sensitive bool, at time.Time) int64 {
	t.Helper()
	b := []byte(text)
	id, _, err := s.Insert(context.Background(), storage.NewClip{Content: b, Text: &text, ContentType: content.Classify(text),
		MIME: "text/plain;charset=utf-8", Hash: content.Hash(b), Sensitive: sensitive, At: at}, storage.DedupOff)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		return nil, true
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["untrusted_content"] != true || m["schema_version"] != float64(1) {
		t.Fatalf("%s: bad envelope %s", name, b)
	}
	return m["data"].(map[string]any), false
}

func TestTools(t *testing.T) {
	cfg := config.Default()
	cfg.MCP.PreviewChars = 20
	cs, s := connect(t, cfg)
	now := time.Now()
	long := "database migration " + strings.Repeat("x", 100)
	idLong := put(t, s, long, false, now.Add(-2*time.Minute))
	idSecret := put(t, s, "database secret", true, now.Add(-time.Minute))
	idURL := put(t, s, "https://example.com", false, now)

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range tools.Tools {
		names = append(names, tl.Name)
	}
	if got := strings.Join(names, ","); strings.Contains(got, "clipboard_copy") || len(names) != 5 {
		t.Fatalf("tools: %s (clipboard_copy must be off by default)", got)
	}

	d, _ := call(t, cs, "clipboard_list", map[string]any{})
	items := d["items"].([]any)
	if len(items) != 2 || d["total"] != float64(2) {
		t.Fatalf("list must hide sensitive: %v", d)
	}
	first := items[1].(map[string]any)
	if first["truncated"] != true || len([]rune(first["preview"].(string))) != 20 {
		t.Fatalf("preview not truncated: %v", first)
	}

	d, _ = call(t, cs, "clipboard_search", map[string]any{"query": "database"})
	if d["total"] != float64(1) {
		t.Fatalf("search: %v", d)
	}
	d, _ = call(t, cs, "clipboard_get", map[string]any{"id": idLong})
	if d["content"] != long {
		t.Fatal("get must return full content")
	}
	if _, isErr := call(t, cs, "clipboard_get", map[string]any{"id": idSecret}); !isErr {
		t.Fatal("sensitive clip exposed via get")
	}
	d, _ = call(t, cs, "clipboard_latest", nil)
	if d["id"] != float64(idURL) {
		t.Fatalf("latest: %v", d)
	}
	d, _ = call(t, cs, "clipboard_stats", nil)
	if d["items"] != float64(3) {
		t.Fatalf("stats: %v", d)
	}
	if _, isErr := call(t, cs, "clipboard_list", map[string]any{"since": "nonsense"}); !isErr {
		t.Fatal("bad since accepted")
	}

	audit, err := os.ReadFile(filepath.Join(filepath.Dir(s.Path()), "mcp-audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(audit), `"tool":"clipboard_get"`) || strings.Contains(string(audit), "database") {
		t.Fatalf("audit log wrong or leaks content: %s", audit)
	}
}

func TestRestrictions(t *testing.T) {
	cfg := config.Default()
	cfg.MCP.MaxAge = "1h"
	cfg.MCP.AllowedTypes = []string{"text"}
	cfg.MCP.AllowClipboardWrite = true
	cs, s := connect(t, cfg)
	old := put(t, s, "old text", false, time.Now().Add(-3*time.Hour))
	url := put(t, s, "https://example.com", false, time.Now())
	recent := put(t, s, "recent text", false, time.Now())

	d, _ := call(t, cs, "clipboard_list", map[string]any{})
	if d["total"] != float64(1) || d["items"].([]any)[0].(map[string]any)["id"] != float64(recent) {
		t.Fatalf("restrictions not applied: %v", d)
	}
	for _, id := range []int64{old, url} {
		if _, isErr := call(t, cs, "clipboard_get", map[string]any{"id": id}); !isErr {
			t.Fatalf("clip %d should be hidden", id)
		}
	}
	tools, _ := cs.ListTools(context.Background(), nil)
	found := false
	for _, tl := range tools.Tools {
		if tl.Name == "clipboard_copy" {
			found = tl.Annotations != nil && tl.Annotations.DestructiveHint != nil && *tl.Annotations.DestructiveHint
		}
	}
	if !found {
		t.Fatal("clipboard_copy should be registered (destructive) when allowed")
	}
}
