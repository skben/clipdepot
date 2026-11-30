// Package config loads, validates and documents clipdepot configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"clipdepot/internal/paths"
)

type Config struct {
	Storage Storage `yaml:"storage"`
	Monitor Monitor `yaml:"monitor"`
	Privacy Privacy `yaml:"privacy"`
	Search  Search  `yaml:"search"`
	MCP     MCP     `yaml:"mcp"`
	Log     Log     `yaml:"log"`
}

type Storage struct {
	Path          string `yaml:"path"`
	MaxItems      int    `yaml:"max_items"`
	RetentionDays int    `yaml:"retention_days"`
	MaxItemBytes  int    `yaml:"max_item_bytes"`
}

type Monitor struct {
	Enabled           bool   `yaml:"enabled"`
	Provider          string `yaml:"provider"`
	PollingIntervalMS int    `yaml:"polling_interval_ms"`
	Deduplicate       string `yaml:"deduplicate"`
	IncludePrimary    bool   `yaml:"include_primary"`
}

type Privacy struct {
	ExcludeApps     []string `yaml:"exclude_apps"`
	ExcludePatterns []string `yaml:"exclude_patterns"`
	DetectSensitive bool     `yaml:"detect_sensitive"`
	StoreSensitive  bool     `yaml:"store_sensitive"`
}

type Search struct {
	Enabled    bool `yaml:"enabled"`
	MaxResults int  `yaml:"max_results"`
}

type MCP struct {
	Enabled             bool     `yaml:"enabled"`
	AllowClipboardWrite bool     `yaml:"allow_clipboard_write"`
	PreviewChars        int      `yaml:"preview_chars"`
	MaxAge              string   `yaml:"max_age"`
	AllowedTypes        []string `yaml:"allowed_types"`
	AuditLog            bool     `yaml:"audit_log"`
}

type Log struct {
	Level string `yaml:"level"`
}

// Default returns the safe defaults (SPEC §9).
func Default() Config {
	return Config{
		Storage: Storage{MaxItems: 10000, RetentionDays: 30, MaxItemBytes: 2 << 20},
		Monitor: Monitor{Enabled: true, Provider: "auto", PollingIntervalMS: 500, Deduplicate: "consecutive"},
		Privacy: Privacy{DetectSensitive: true},
		Search:  Search{Enabled: true, MaxResults: 100},
		MCP:     MCP{Enabled: true, PreviewChars: 200, AuditLog: true},
		Log:     Log{Level: "info"},
	}
}

// ContentTypes are the valid content_type values.
var ContentTypes = []string{"text", "code", "url", "image", "html", "binary"}

// Load reads path (or the default path when empty). A missing file yields defaults.
func Load(path string) (Config, string, error) {
	cfg := Default()
	if path == "" {
		p, err := paths.ConfigFile()
		if err != nil {
			return cfg, "", err
		}
		path = p
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, path, cfg.Validate()
	}
	if err != nil {
		return cfg, path, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return cfg, path, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, path, cfg.Validate()
}

// Validate checks ranges and enumerations.
func (c *Config) Validate() error {
	var errs []string
	add := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if c.Storage.MaxItems < 1 {
		add("storage.max_items must be >= 1 (got %d)", c.Storage.MaxItems)
	}
	if c.Storage.RetentionDays < 0 {
		add("storage.retention_days must be >= 0 (got %d)", c.Storage.RetentionDays)
	}
	if c.Storage.MaxItemBytes < 1 || c.Storage.MaxItemBytes > 64<<20 {
		add("storage.max_item_bytes must be in 1..67108864 (got %d)", c.Storage.MaxItemBytes)
	}
	switch c.Monitor.Provider {
	case "auto", "x11", "wayland", "darwin", "windows", "mock":
	default:
		add("monitor.provider must be one of auto|x11|wayland|darwin|windows (got %q)", c.Monitor.Provider)
	}
	if c.Monitor.PollingIntervalMS < 100 {
		add("monitor.polling_interval_ms must be >= 100 (got %d)", c.Monitor.PollingIntervalMS)
	}
	switch c.Monitor.Deduplicate {
	case "off", "consecutive", "global":
	default:
		add("monitor.deduplicate must be off|consecutive|global (got %q)", c.Monitor.Deduplicate)
	}
	for _, p := range c.Privacy.ExcludePatterns {
		if _, err := regexp.Compile(p); err != nil {
			add("privacy.exclude_patterns: invalid regex %q: %v", p, err)
		}
	}
	if c.Search.MaxResults < 1 || c.Search.MaxResults > 10000 {
		add("search.max_results must be in 1..10000 (got %d)", c.Search.MaxResults)
	}
	if c.MCP.PreviewChars < 20 || c.MCP.PreviewChars > 10000 {
		add("mcp.preview_chars must be in 20..10000 (got %d)", c.MCP.PreviewChars)
	}
	if c.MCP.MaxAge != "" {
		if _, err := ParseDuration(c.MCP.MaxAge); err != nil {
			add("mcp.max_age: %v", err)
		}
	}
	for _, t := range c.MCP.AllowedTypes {
		if !validType(t) {
			add("mcp.allowed_types: unknown type %q", t)
		}
	}
	switch strings.ToLower(c.Log.Level) {
	case "debug", "info", "warn", "error":
	default:
		add("log.level must be debug|info|warn|error (got %q)", c.Log.Level)
	}
	if len(errs) > 0 {
		return &ValidationError{Problems: errs}
	}
	return nil
}

// ValidationError lists all invalid settings.
type ValidationError struct{ Problems []string }

func (e *ValidationError) Error() string {
	return "invalid configuration: " + strings.Join(e.Problems, "; ")
}

func validType(t string) bool {
	for _, v := range ContentTypes {
		if v == t {
			return true
		}
	}
	return false
}

// DBPath resolves the database path.
func (c *Config) DBPath() (string, error) {
	if c.Storage.Path != "" {
		return expandHome(c.Storage.Path)
	}
	dir, err := paths.DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "clipdepot.db"), nil
}

func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, p[1:]), nil
	}
	return p, nil
}

// ParseDuration accepts Go durations plus a "d" (days) suffix, e.g. "7d", "1d12h".
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty duration")
	}
	var total time.Duration
	if i := strings.Index(s, "d"); i > 0 {
		days, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, fmt.Errorf("invalid duration %q", s)
		}
		total = time.Duration(days) * 24 * time.Hour
		s = s[i+1:]
		if s == "" {
			return total, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (use e.g. 30m, 2h, 7d)", s)
	}
	if total+d < 0 {
		return 0, fmt.Errorf("negative duration %q", s)
	}
	return total + d, nil
}

// ParseSince accepts a duration ("2h", "7d") or an RFC 3339 timestamp / YYYY-MM-DD date.
func ParseSince(s string, now time.Time) (time.Time, error) {
	if d, err := ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q: use a duration (30m, 2h, 7d), RFC 3339 or YYYY-MM-DD", s)
}

// Set updates a single dotted key in the YAML file at path, creating it if needed.
func Set(path, key, value string) error {
	cfg, _, err := Load(path)
	var verr *ValidationError
	if err != nil && !errors.As(err, &verr) {
		return err
	}
	node := map[string]any{}
	raw, _ := yaml.Marshal(cfg)
	if err := yaml.Unmarshal(raw, &node); err != nil {
		return err
	}
	parts := strings.Split(key, ".")
	if len(parts) != 2 {
		return fmt.Errorf("key must be section.name, e.g. storage.max_items")
	}
	sec, ok := node[parts[0]].(map[string]any)
	if !ok {
		return fmt.Errorf("unknown section %q", parts[0])
	}
	cur, ok := sec[parts[1]]
	if !ok {
		return fmt.Errorf("unknown key %q", key)
	}
	var v any
	switch cur.(type) {
	case bool:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s expects true/false", key)
		}
		v = b
	case int:
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s expects an integer", key)
		}
		v = n
	case []any, nil:
		if value == "" {
			v = []string{}
		} else {
			v = strings.Split(value, ",")
		}
	default:
		v = value
	}
	sec[parts[1]] = v
	out, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	var check Config = Default()
	dec := yaml.NewDecoder(bytes.NewReader(out))
	dec.KnownFields(true)
	if err := dec.Decode(&check); err != nil {
		return err
	}
	if err := check.Validate(); err != nil {
		return err
	}
	if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

// Example is the commented default configuration written by `config init`.
const Example = `# clipdepot configuration. All values shown are the defaults.
storage:
  path: ""                 # empty = platform default (~/.local/share/clipdepot/clipdepot.db)
  max_items: 10000         # favorites are never pruned
  retention_days: 30       # 0 = keep forever
  max_item_bytes: 2097152  # larger clips are ignored

monitor:
  enabled: true
  provider: auto           # auto | x11 | wayland | darwin | windows
  polling_interval_ms: 500 # only for polling providers
  deduplicate: consecutive # off | consecutive | global
  include_primary: false   # X11/Wayland PRIMARY selection (not implemented yet)

privacy:
  exclude_apps: []         # matched against source application (not available on Wayland)
  exclude_patterns: []     # Go regular expressions; matching clips are not stored
  detect_sensitive: true   # secret/token/credit card detector
  store_sensitive: false   # false = detected secrets are never stored

search:
  enabled: true
  max_results: 100

mcp:
  enabled: true
  allow_clipboard_write: false # expose clipboard_copy to agents
  preview_chars: 200
  max_age: ""              # e.g. "7d": agents only see recent clips
  allowed_types: []        # e.g. [text, code, url]; empty = all
  audit_log: true          # log tool calls (never contents)

log:
  level: info
`
