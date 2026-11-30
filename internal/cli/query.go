package cli

import (
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"clipdepot/internal/config"
	"clipdepot/internal/content"
	"clipdepot/internal/output"
	"clipdepot/internal/storage"
)

type filterFlags struct {
	limit, offset    int
	typ, since       string
	favorites        bool
	includeSensitive bool
}

func (f *filterFlags) register(cmd *cobra.Command, favorites bool) {
	fl := cmd.Flags()
	fl.IntVarP(&f.limit, "limit", "n", 20, "maximum number of items")
	fl.IntVar(&f.offset, "offset", 0, "items to skip")
	fl.StringVarP(&f.typ, "type", "t", "", "filter by content type: "+strings.Join(config.ContentTypes, ", "))
	fl.StringVar(&f.since, "since", "", "only items seen since a duration (30m, 2h, 7d) or a date (RFC 3339, YYYY-MM-DD)")
	fl.BoolVar(&f.includeSensitive, "include-sensitive", false, "include items flagged as sensitive")
	if favorites {
		fl.BoolVar(&f.favorites, "favorites", false, "only favorites")
	}
}

func (f *filterFlags) build(max int) (storage.Filter, error) {
	if f.limit < 1 {
		return storage.Filter{}, usagef("--limit must be >= 1")
	}
	if f.limit > max {
		f.limit = max
	}
	if f.offset < 0 {
		return storage.Filter{}, usagef("--offset must be >= 0")
	}
	out := storage.Filter{Limit: f.limit, Offset: f.offset, Type: f.typ, FavoritesOnly: f.favorites, IncludeSensitive: f.includeSensitive}
	if f.typ != "" {
		ok := false
		for _, t := range config.ContentTypes {
			ok = ok || t == f.typ
		}
		if !ok {
			return out, usagef("unknown --type %q (use %s)", f.typ, strings.Join(config.ContentTypes, ", "))
		}
	}
	if f.since != "" {
		t, err := config.ParseSince(f.since, time.Now())
		if err != nil {
			return out, usagef("%v", err)
		}
		out.Since = t
	}
	return out, nil
}

func (g *globals) printList(clips []storage.Clip, total int) error {
	if g.jsonOut {
		items := make([]ClipJSON, 0, len(clips))
		for i := range clips {
			items = append(items, toJSON(&clips[i]))
		}
		return g.json(ListJSON{Items: items, Total: total})
	}
	if len(clips) == 0 {
		fmt.Fprintln(g.stderr, "no clips")
		return nil
	}
	w := tabwriter.NewWriter(g.stdout, 0, 0, 2, ' ', 0)
	for i := range clips {
		c := &clips[i]
		mark := " "
		if c.IsFavorite {
			mark = "★"
		}
		fmt.Fprintf(w, "%d\t%s\t%s%s\t%s\n", c.ID, c.LastSeenAt.Local().Format("2006-01-02 15:04"), mark, c.ContentType, content.Preview(c.Text(), 80))
	}
	return w.Flush()
}

func cmdList(g *globals) *cobra.Command {
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show clipboard history, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			flt, err := f.build(g.cfg.Search.MaxResults * 100)
			if err != nil {
				return err
			}
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			clips, total, err := s.List(cmd.Context(), flt)
			if err != nil {
				return err
			}
			return g.printList(clips, total)
		},
	}
	f.register(cmd, true)
	return cmd
}

func cmdSearch(g *globals) *cobra.Command {
	var f filterFlags
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: `Full-text search (words match as prefixes, "quoted phrase" exactly)`,
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !g.cfg.Search.Enabled {
				return output.Errorf(output.CodeInvalidArgument, "search is disabled in the configuration")
			}
			flt, err := f.build(g.cfg.Search.MaxResults)
			if err != nil {
				return err
			}
			q := strings.Join(args, " ")
			if storage.BuildMatch(q) == "" {
				return usagef("empty search query")
			}
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			clips, total, err := s.Search(cmd.Context(), q, flt)
			if err != nil {
				return err
			}
			return g.printList(clips, total)
		},
	}
	f.register(cmd, true)
	return cmd
}

type showFlags struct {
	format           string
	raw              bool
	includeSensitive bool
}

func (sf *showFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&sf.format, "format", "text", "text|json")
	cmd.Flags().BoolVar(&sf.raw, "raw", false, "write the original bytes with no trailing newline")
	cmd.Flags().BoolVar(&sf.includeSensitive, "include-sensitive", false, "allow showing an item flagged as sensitive")
}

func (g *globals) show(c *storage.Clip, sf *showFlags) error {
	switch {
	case g.jsonOut || sf.format == "json":
		g.jsonOut = true
		return g.json(toJSON(c))
	case sf.format != "text":
		return usagef("--format must be text or json")
	case sf.raw:
		_, err := g.stdout.Write(c.Content)
		return err
	default:
		if c.ContentText == nil {
			return output.Errorf(output.CodeInvalidArgument, "clip %d is binary (%s); use --raw or --format json", c.ID, c.MIME)
		}
		text := *c.ContentText
		if isTerminal(g.stdout) && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		_, err := fmt.Fprint(g.stdout, text)
		return err
	}
}

func parseID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, usagef("invalid id %q", s)
	}
	return id, nil
}

func cmdGet(g *globals) *cobra.Command {
	var sf showFlags
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Print one clip",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := parseID(args[0])
			if err != nil {
				return err
			}
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			c, err := s.Get(cmd.Context(), id, sf.includeSensitive)
			if err != nil {
				return notFound(err, id)
			}
			return g.show(c, &sf)
		},
	}
	sf.register(cmd)
	return cmd
}

func notFound(err error, id int64) error {
	if err == storage.ErrNotFound {
		return output.Errorf(output.CodeNotFound, "clip %d not found", id)
	}
	return err
}

func cmdLatest(g *globals) *cobra.Command {
	var sf showFlags
	var typ string
	cmd := &cobra.Command{
		Use:   "latest",
		Short: "Print the most recent clip",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			c, err := s.Latest(cmd.Context(), storage.Filter{Type: typ, IncludeSensitive: sf.includeSensitive})
			if err == storage.ErrNotFound {
				return output.Errorf(output.CodeNotFound, "clipboard history is empty")
			}
			if err != nil {
				return err
			}
			return g.show(c, &sf)
		},
	}
	sf.register(cmd)
	cmd.Flags().StringVarP(&typ, "type", "t", "", "latest clip of this type")
	return cmd
}

func cmdStats(g *globals) *cobra.Command {
	return &cobra.Command{
		Use:   "stats",
		Short: "Show history statistics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := g.openStore()
			if err != nil {
				return err
			}
			defer s.Close()
			st, err := s.Stats(cmd.Context())
			if err != nil {
				return err
			}
			if g.jsonOut {
				return g.json(st)
			}
			w := tabwriter.NewWriter(g.stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintf(w, "items\t%d (favorites %d, sensitive %d)\n", st.Items, st.Favorites, st.Sensitive)
			fmt.Fprintf(w, "content\t%s\n", human(st.Bytes))
			fmt.Fprintf(w, "database\t%s (%s)\n", human(st.DBBytes), s.Path())
			var types []string
			for _, t := range config.ContentTypes {
				if n := st.Types[t]; n > 0 {
					types = append(types, fmt.Sprintf("%s %d", t, n))
				}
			}
			fmt.Fprintf(w, "types\t%s\n", strings.Join(types, ", "))
			if st.First != nil {
				fmt.Fprintf(w, "first\t%s\n", st.First.Local().Format("2006-01-02 15:04:05"))
				fmt.Fprintf(w, "last\t%s\n", st.Last.Local().Format("2006-01-02 15:04:05"))
			}
			return w.Flush()
		},
	}
}

func human(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
