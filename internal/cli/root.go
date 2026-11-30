// Package cli implements the clipdepot command line.
package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"clipdepot/internal/config"
	"clipdepot/internal/output"
	"clipdepot/internal/storage"
)

// Build information, set by main.
var (
	Version = "dev"
	Commit  = ""
)

type globals struct {
	configPath string
	dbPath     string
	jsonOut    bool
	pretty     bool
	logLevel   string

	cfg     config.Config
	cfgFile string
	stdout  io.Writer
	stderr  io.Writer
	stdin   io.Reader
}

// Execute runs the CLI and returns the process exit code.
func Execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	g := &globals{stdout: stdout, stderr: stderr, stdin: stdin}
	root := newRoot(g)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.Execute()
	if err == nil {
		return output.ExitOK
	}
	var e *output.Error
	var verr *config.ValidationError
	switch {
	case errors.As(err, &verr):
		e = output.Errorf(output.CodeInvalidConfig, "%s", verr.Error())
	case errors.Is(err, storage.ErrNotFound):
		e = output.Errorf(output.CodeNotFound, "%s", err.Error())
	case isUsage(err):
		e = output.Errorf(output.CodeInvalidArgument, "%s", err.Error())
	default:
		e = output.AsError(err)
	}
	if g.jsonOut {
		_ = output.WriteErrorJSON(stderr, e)
	} else {
		fmt.Fprintf(stderr, "clipdepot: %s\n", e.Message)
	}
	return e.Exit
}

type usageError struct{ error }

func usagef(format string, a ...any) error { return usageError{fmt.Errorf(format, a...)} }

func isUsage(err error) bool {
	var u usageError
	if errors.As(err, &u) {
		return true
	}
	msg := err.Error()
	for _, p := range []string{"unknown command", "unknown flag", "unknown shorthand", "accepts ", "requires at least", "invalid argument", "flag needs an argument"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

func newRoot(g *globals) *cobra.Command {
	root := &cobra.Command{
		Use:           "clipdepot",
		Short:         "Local clipboard history for the terminal and AI agents",
		Long:          "clipdepot records your clipboard history locally (SQLite) and exposes it via CLI and an MCP server for AI agents.",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Name() == "version" || cmd.Name() == "help" || (cmd.Parent() != nil && cmd.Parent().Name() == "config" && cmd.Name() != "show" && cmd.Name() != "validate") {
				return nil
			}
			return g.loadConfig()
		},
	}
	pf := root.PersistentFlags()
	pf.StringVar(&g.configPath, "config", "", "configuration file (default: platform config dir)")
	pf.StringVar(&g.dbPath, "db", "", "database file (overrides storage.path)")
	pf.BoolVar(&g.jsonOut, "json", false, "JSON output (schema v1)")
	pf.BoolVar(&g.pretty, "pretty", false, "indent JSON output")
	pf.StringVar(&g.logLevel, "log-level", "", "debug|info|warn|error (overrides log.level)")

	root.AddCommand(
		cmdStart(g), cmdStop(g), cmdStatus(g), cmdPause(g, true), cmdPause(g, false),
		cmdList(g), cmdGet(g), cmdLatest(g), cmdSearch(g),
		cmdCopy(g), cmdDelete(g), cmdFavorite(g), cmdClear(g), cmdStats(g),
		cmdConfig(g), cmdService(g), cmdMCP(g), cmdVersion(g), cmdDoctor(g),
	)
	return root
}

func (g *globals) loadConfig() error {
	cfg, path, err := config.Load(g.configPath)
	if err != nil {
		return err
	}
	if g.dbPath != "" {
		cfg.Storage.Path = g.dbPath
	}
	if g.logLevel != "" {
		cfg.Log.Level = g.logLevel
		if err := cfg.Validate(); err != nil {
			return err
		}
	}
	g.cfg, g.cfgFile = cfg, path
	return nil
}

func (g *globals) openStore() (*storage.Store, error) {
	p, err := g.cfg.DBPath()
	if err != nil {
		return nil, err
	}
	return storage.Open(p)
}

func (g *globals) logger(w io.Writer) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(g.cfg.Log.Level))
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: lvl}))
}

func (g *globals) json(data any) error { return output.WriteJSON(g.stdout, data, g.pretty) }

// ClipJSON is the stable JSON representation of a clip.
type ClipJSON struct {
	ID                int64     `json:"id"`
	Content           string    `json:"content"`
	Encoding          string    `json:"encoding"`
	ContentType       string    `json:"content_type"`
	MIME              string    `json:"mime"`
	CreatedAt         time.Time `json:"created_at"`
	LastSeenAt        time.Time `json:"last_seen_at"`
	SizeBytes         int64     `json:"size_bytes"`
	IsFavorite        bool      `json:"is_favorite"`
	IsSensitive       bool      `json:"is_sensitive"`
	SourceApplication *string   `json:"source_application"`
}

func toJSON(c *storage.Clip) ClipJSON {
	j := ClipJSON{ID: c.ID, ContentType: c.ContentType, MIME: c.MIME, CreatedAt: c.CreatedAt.UTC(), LastSeenAt: c.LastSeenAt.UTC(),
		SizeBytes: c.SizeBytes, IsFavorite: c.IsFavorite, IsSensitive: c.IsSensitive, SourceApplication: c.SourceApplication}
	if c.ContentText != nil && utf8.ValidString(*c.ContentText) {
		j.Content, j.Encoding = *c.ContentText, "utf-8"
	} else {
		j.Content, j.Encoding = base64.StdEncoding.EncodeToString(c.Content), "base64"
	}
	return j
}

// ListJSON is the JSON for list/search results.
type ListJSON struct {
	Items []ClipJSON `json:"items"`
	Total int        `json:"total"`
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
