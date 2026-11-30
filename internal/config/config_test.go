package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestDefaultsAndExampleAgree(t *testing.T) {
	d := Default()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.MCP.AllowClipboardWrite || d.Privacy.StoreSensitive || !d.Privacy.DetectSensitive {
		t.Fatal("unsafe defaults")
	}
	var fromExample Config
	if err := yaml.Unmarshal([]byte(Example), &fromExample); err != nil {
		t.Fatal(err)
	}
	a, _ := yaml.Marshal(d)
	b, _ := yaml.Marshal(fromExample)
	if string(a) != string(b) {
		t.Fatalf("Example differs from Default:\n%s\nvs\n%s", a, b)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "none.yaml")
	if cfg, _, err := Load(missing); err != nil || cfg.Storage.MaxItems != 10000 {
		t.Fatalf("missing file: %v", err)
	}
	p := filepath.Join(dir, "c.yaml")
	os.WriteFile(p, []byte("storage:\n  max_items: 5\n"), 0o600)
	cfg, _, err := Load(p)
	if err != nil || cfg.Storage.MaxItems != 5 || cfg.Storage.RetentionDays != 30 {
		t.Fatalf("partial file: %+v %v", cfg.Storage, err)
	}
	os.WriteFile(p, []byte("storage:\n  max_itemz: 5\n"), 0o600)
	if _, _, err := Load(p); err == nil {
		t.Fatal("unknown key accepted")
	}
	os.WriteFile(p, []byte("monitor:\n  polling_interval_ms: 10\nprivacy:\n  exclude_patterns: ['(']\n"), 0o600)
	_, _, err = Load(p)
	if err == nil || !strings.Contains(err.Error(), "polling_interval_ms") || !strings.Contains(err.Error(), "exclude_patterns") {
		t.Fatalf("validation: %v", err)
	}
	os.WriteFile(p, nil, 0o600)
	if _, _, err := Load(p); err != nil {
		t.Fatalf("empty file: %v", err)
	}
}

func TestSet(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "c.yaml")
	if err := Set(p, "mcp.allow_clipboard_write", "true"); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "privacy.exclude_apps", "keepassxc,1password"); err != nil {
		t.Fatal(err)
	}
	if err := Set(p, "storage.max_items", "0"); err == nil {
		t.Fatal("invalid value accepted")
	}
	if err := Set(p, "storage.nope", "1"); err == nil {
		t.Fatal("unknown key accepted")
	}
	cfg, _, err := Load(p)
	if err != nil || !cfg.MCP.AllowClipboardWrite || len(cfg.Privacy.ExcludeApps) != 2 {
		t.Fatalf("%+v %v", cfg, err)
	}
}

func TestParseDurationAndSince(t *testing.T) {
	for in, want := range map[string]time.Duration{"30m": 30 * time.Minute, "2h": 2 * time.Hour, "7d": 7 * 24 * time.Hour, "1d12h": 36 * time.Hour} {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "x", "d", "7days"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if got, _ := ParseSince("2h", now); !got.Equal(now.Add(-2 * time.Hour)) {
		t.Error(got)
	}
	if got, err := ParseSince("2026-11-28T10:00:00Z", now); err != nil || got.Hour() != 10 {
		t.Error(got, err)
	}
	if _, err := ParseSince("2026-11-28", now); err != nil {
		t.Error(err)
	}
}
