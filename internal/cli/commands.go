package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"clipdepot/internal/config"
	"clipdepot/internal/daemon"
	"clipdepot/internal/ipc"
	"clipdepot/internal/mcpserver"
	"clipdepot/internal/output"
	"clipdepot/internal/paths"
)

// viaDaemon calls the daemon; ok=false means it is not running.
func viaDaemon(ctx context.Context, method string, params, result any) (bool, error) {
	err := ipc.Call(ctx, method, params, result)
	var e *output.Error
	if errors.As(err, &e) && e.Code == output.CodeDaemonNotRunning {
		return false, nil
	}
	return true, err
}

type startFlags struct {
	foreground        bool
	excludeApps       []string
	excludePatterns   []string
	maxItems          int
	retentionDays     int
	disableMonitoring bool
}

func (sf *startFlags) apply(cmd *cobra.Command, cfg *config.Config) error {
	if cmd.Flags().Changed("exclude-app") {
		cfg.Privacy.ExcludeApps = append(cfg.Privacy.ExcludeApps, sf.excludeApps...)
	}
	if cmd.Flags().Changed("exclude-pattern") {
		cfg.Privacy.ExcludePatterns = append(cfg.Privacy.ExcludePatterns, sf.excludePatterns...)
	}
	if cmd.Flags().Changed("max-items") {
		cfg.Storage.MaxItems = sf.maxItems
	}
	if cmd.Flags().Changed("retention-days") {
		cfg.Storage.RetentionDays = sf.retentionDays
	}
	if sf.disableMonitoring {
		cfg.Monitor.Enabled = false
	}
	return cfg.Validate()
}

func cmdStart(g *globals) *cobra.Command {
	var sf startFlags
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start the clipboard monitor daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := sf.apply(cmd, &g.cfg); err != nil {
				return err
			}
			if sf.foreground {
				ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
				defer stop()
				return daemon.Run(ctx, daemon.Options{Config: g.cfg, Version: Version, Log: g.logger(g.stderr)})
			}
			var st daemon.Status
			if ok, _ := viaDaemon(cmd.Context(), "status", nil, &st); ok {
				return output.Errorf(output.CodeInternal, "daemon already running (pid %d)", st.PID)
			}
			args := []string{"start", "--foreground"}
			cmd.Flags().Visit(func(f *pflag.Flag) { // forward every flag the user set
				if f.Name == "foreground" || f.Name == "json" || f.Name == "pretty" {
					return
				}
				if sv, ok := f.Value.(pflag.SliceValue); ok {
					for _, v := range sv.GetSlice() {
						args = append(args, "--"+f.Name+"="+v)
					}
					return
				}
				args = append(args, "--"+f.Name+"="+f.Value.String())
			})
			logPath, err := daemonLogPath()
			if err != nil {
				return err
			}
			pid, err := spawnDetached(args, logPath)
			if err != nil {
				return err
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(100 * time.Millisecond)
				if ok, err := viaDaemon(cmd.Context(), "status", nil, &st); ok && err == nil {
					if g.jsonOut {
						return g.json(st)
					}
					fmt.Fprintf(g.stdout, "clipdepot daemon started (pid %d, provider %s)\n", st.PID, orNone(st.Provider))
					return nil
				}
				if !processAlive(pid) {
					break
				}
			}
			return output.Errorf(output.CodeInternal, "daemon did not start; see %s", logPath)
		},
	}
	f := cmd.Flags()
	f.BoolVarP(&sf.foreground, "foreground", "f", false, "run in the foreground, logging to stderr")
	f.StringSliceVar(&sf.excludeApps, "exclude-app", nil, "do not record clips from this application (repeatable)")
	f.StringSliceVar(&sf.excludePatterns, "exclude-pattern", nil, "do not record clips matching this regex (repeatable)")
	f.IntVar(&sf.maxItems, "max-items", 0, "maximum stored clips (favorites excluded)")
	f.IntVar(&sf.retentionDays, "retention-days", 0, "delete clips older than N days (0 = never)")
	f.BoolVar(&sf.disableMonitoring, "disable-monitoring", false, "serve IPC/copy without recording the clipboard")
	return cmd
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func daemonLogPath() (string, error) {
	dir, err := paths.DataDir()
	if err != nil {
		return "", err
	}
	if err := paths.EnsureDir(dir); err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon.log"), nil
}

func cmdStop(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "stop",
		Short: "Stop the daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ok, err := viaDaemon(cmd.Context(), "shutdown", nil, nil)
			if !ok {
				return output.Errorf(output.CodeDaemonNotRunning, "daemon not running")
			}
			if err != nil {
				return err
			}
			for i := 0; i < 50; i++ {
				time.Sleep(100 * time.Millisecond)
				if ok, _ := viaDaemon(cmd.Context(), "status", nil, nil); !ok {
					break
				}
			}
			if g.jsonOut {
				return g.json(map[string]bool{"stopped": true})
			}
			fmt.Fprintln(g.stdout, "clipdepot daemon stopped")
			return nil
		},
	}
}

func cmdStatus(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show daemon status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var st daemon.Status
			ok, err := viaDaemon(cmd.Context(), "status", nil, &st)
			if err != nil {
				return err
			}
			if !ok {
				if g.jsonOut {
					_ = g.json(daemon.Status{Running: false})
				} else {
					fmt.Fprintln(g.stdout, "daemon: not running")
				}
				return output.Errorf(output.CodeDaemonNotRunning, "daemon not running")
			}
			if g.jsonOut {
				return g.json(st)
			}
			w := tabwriter.NewWriter(g.stdout, 0, 0, 2, ' ', 0)
			state := "running"
			if st.Paused {
				state = "running (paused)"
			}
			fmt.Fprintf(w, "daemon\t%s, pid %d, since %s\n", state, st.PID, st.StartedAt.Local().Format("2006-01-02 15:04:05"))
			fmt.Fprintf(w, "provider\t%s\n", orNone(st.Provider))
			fmt.Fprintf(w, "monitoring\t%v\n", st.Monitoring)
			fmt.Fprintf(w, "captured\t%d (skipped %d) since start\n", st.Captured, st.Skipped)
			fmt.Fprintf(w, "items\t%d\n", st.Items)
			fmt.Fprintf(w, "database\t%s\n", st.DBPath)
			return w.Flush()
		},
	}
}

func cmdPause(g *globals, pause bool) *cobra.Command {
	name, short := "resume", "Resume recording"
	if pause {
		name, short = "pause", "Pause recording (until resume or restart)"
	}
	return &cobra.Command{
		Use:   name,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ok, err := viaDaemon(cmd.Context(), name, nil, nil)
			if !ok {
				return output.Errorf(output.CodeDaemonNotRunning, "daemon not running")
			}
			if err != nil {
				return err
			}
			if g.jsonOut {
				return g.json(map[string]bool{"paused": pause})
			}
			fmt.Fprintf(g.stdout, "recording %sd\n", name)
			return nil
		},
	}
}

func cmdCopy(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "copy <id>",
		Short: "Restore a clip into the system clipboard (requires the daemon)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(args[0])
			if err != nil {
				return err
			}
			var res daemon.IDParams
			ok, err := viaDaemon(cmd.Context(), "copy", daemon.IDParams{ID: id}, &res)
			if !ok {
				return output.Errorf(output.CodeDaemonNotRunning, "copy needs the daemon to own the clipboard: run `clipdepot start` first")
			}
			if err != nil {
				return err
			}
			if g.jsonOut {
				return g.json(res)
			}
			fmt.Fprintf(g.stdout, "clip %d copied to clipboard\n", id)
			return nil
		},
	}
}

func cmdDelete(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>...",
		Short: "Permanently delete clips",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var ids []int64
			for _, a := range args {
				id, err := parseID(a)
				if err != nil {
					return err
				}
				ids = append(ids, id)
			}
			var res daemon.CountResult
			ok, err := viaDaemon(cmd.Context(), "delete", daemon.DeleteParams{IDs: ids}, &res)
			if !ok {
				s, err2 := g.openStore()
				if err2 != nil {
					return err2
				}
				defer s.Close()
				res.Count, err = s.Delete(cmd.Context(), ids...)
			}
			if err != nil {
				return err
			}
			if res.Count == 0 {
				return output.Errorf(output.CodeNotFound, "no matching clips")
			}
			if g.jsonOut {
				return g.json(res)
			}
			fmt.Fprintf(g.stdout, "deleted %d clip(s)\n", res.Count)
			return nil
		},
	}
}

func cmdFavorite(g *globals) *cobra.Command {
	var remove bool
	cmd := &cobra.Command{
		Use:   "favorite <id>",
		Short: "Mark a clip as favorite (kept by retention and clear)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(args[0])
			if err != nil {
				return err
			}
			p := daemon.FavoriteParams{ID: id, Favorite: !remove}
			ok, err := viaDaemon(cmd.Context(), "favorite", p, nil)
			if !ok {
				s, err2 := g.openStore()
				if err2 != nil {
					return err2
				}
				defer s.Close()
				err = notFound(s.SetFavorite(cmd.Context(), id, !remove), id)
			}
			if err != nil {
				return err
			}
			if g.jsonOut {
				return g.json(p)
			}
			if remove {
				fmt.Fprintf(g.stdout, "clip %d removed from favorites\n", id)
			} else {
				fmt.Fprintf(g.stdout, "clip %d marked as favorite\n", id)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&remove, "remove", false, "remove the favorite mark")
	return cmd
}

func cmdClear(g *globals) *cobra.Command {
	var force, favs bool
	cmd := &cobra.Command{
		Use:   "clear",
		Short: "Delete the whole history (favorites are kept unless --include-favorites)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !force {
				if !isTerminal(os.Stdin) {
					return usagef("refusing to clear without --force when stdin is not a terminal")
				}
				what := "all clips except favorites"
				if favs {
					what = "ALL clips including favorites"
				}
				fmt.Fprintf(g.stderr, "Permanently delete %s? [y/N] ", what)
				line, _ := bufio.NewReader(g.stdin).ReadString('\n')
				if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
					return output.Errorf(output.CodeInvalidArgument, "aborted")
				}
			}
			var res daemon.CountResult
			ok, err := viaDaemon(cmd.Context(), "clear", daemon.ClearParams{IncludeFavorites: favs}, &res)
			if !ok {
				s, err2 := g.openStore()
				if err2 != nil {
					return err2
				}
				defer s.Close()
				res.Count, err = s.Clear(cmd.Context(), favs)
			}
			if err != nil {
				return err
			}
			if g.jsonOut {
				return g.json(res)
			}
			fmt.Fprintf(g.stdout, "deleted %d clip(s)\n", res.Count)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&favs, "include-favorites", false, "also delete favorites")
	return cmd
}

func cmdConfig(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage configuration"}
	cfgPath := func() (string, error) {
		if g.configPath != "" {
			return g.configPath, nil
		}
		return paths.ConfigFile()
	}
	cmd.AddCommand(
		&cobra.Command{Use: "path", Short: "Print file locations", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			c, _ := cfgPath()
			cfg, _, _ := config.Load(g.configPath)
			if g.dbPath != "" {
				cfg.Storage.Path = g.dbPath
			}
			db, _ := cfg.DBPath()
			sock, _ := ipc.SocketPath()
			data, _ := paths.DataDir()
			m := map[string]string{"config": c, "database": db, "socket": sock, "daemon_log": filepath.Join(data, "daemon.log"), "mcp_audit_log": filepath.Join(filepath.Dir(db), "mcp-audit.log")}
			if g.jsonOut {
				return g.json(m)
			}
			for _, k := range []string{"config", "database", "socket", "daemon_log", "mcp_audit_log"} {
				fmt.Fprintf(g.stdout, "%-14s %s\n", k, m[k])
			}
			return nil
		}},
		&cobra.Command{Use: "show", Short: "Print the effective configuration", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			if g.jsonOut { // same keys as the YAML file
				raw, err := yaml.Marshal(g.cfg)
				if err != nil {
					return err
				}
				var m map[string]any
				if err := yaml.Unmarshal(raw, &m); err != nil {
					return err
				}
				return g.json(m)
			}
			return printYAML(g.stdout, g.cfg)
		}},
		&cobra.Command{Use: "validate", Short: "Validate the configuration file", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			fmt.Fprintf(g.stdout, "%s: ok\n", g.cfgFile)
			return nil
		}},
		&cobra.Command{Use: "init", Short: "Write a commented default configuration file", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error {
			p, err := cfgPath()
			if err != nil {
				return err
			}
			if _, err := os.Stat(p); err == nil {
				return output.Errorf(output.CodeInvalidArgument, "%s already exists", p)
			}
			if err := paths.EnsureDir(filepath.Dir(p)); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(config.Example), 0o600); err != nil {
				return err
			}
			fmt.Fprintln(g.stdout, p)
			return nil
		}},
		&cobra.Command{Use: "set <key> <value>", Short: "Set a value, e.g. config set mcp.allow_clipboard_write true", Args: cobra.ExactArgs(2), RunE: func(_ *cobra.Command, a []string) error {
			p, err := cfgPath()
			if err != nil {
				return err
			}
			if err := config.Set(p, a[0], a[1]); err != nil {
				var verr *config.ValidationError
				if errors.As(err, &verr) {
					return err
				}
				return usagef("%v", err)
			}
			fmt.Fprintf(g.stdout, "%s = %s (restart the daemon to apply)\n", a[0], a[1])
			return nil
		}},
	)
	return cmd
}

func cmdMCP(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdio (for Claude Code, Codex and other agents)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !g.cfg.MCP.Enabled {
				return output.Errorf(output.CodeInvalidConfig, "MCP is disabled (mcp.enabled: false)")
			}
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			srv, h, err := mcpserver.New(g.cfg, s, Version)
			if err != nil {
				return err
			}
			defer h.Close()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = srv.Run(ctx, &mcp.StdioTransport{})
			if ctx.Err() != nil {
				return nil
			}
			return err
		},
	}
}

func cmdVersion(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if g.jsonOut {
				return g.json(map[string]any{"version": Version, "commit": Commit, "json_schema_version": output.SchemaVersion, "db_schema": "sqlite+fts5"})
			}
			fmt.Fprintf(g.stdout, "clipdepot %s", Version)
			if Commit != "" {
				fmt.Fprintf(g.stdout, " (%s)", Commit)
			}
			fmt.Fprintln(g.stdout)
			return nil
		},
	}
}
