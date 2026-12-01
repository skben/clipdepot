package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"clipdepot/internal/clipboard"
	"clipdepot/internal/clipboard/detect"
	"clipdepot/internal/privacy"
)

// cmdDoctor checks provider detection and reads the live clipboard once (content is not printed).
func cmdDoctor(g *globals) *cobra.Command {
	var show bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check which clipboard provider works on this system",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := detect.Open(g.cfg.Monitor.Provider, detect.Options{Log: g.logger(g.stderr), PollInterval: time.Duration(g.cfg.Monitor.PollingIntervalMS) * time.Millisecond})
			if err != nil {
				return err
			}
			defer p.Close()
			fmt.Fprintf(g.stdout, "provider: %s\n", p.Name())
			item, err := p.Read(cmd.Context(), clipboard.TextMIMEs, g.cfg.Storage.MaxItemBytes)
			switch {
			case err != nil:
				fmt.Fprintf(g.stdout, "read:     %v\n", err)
			case show:
				fmt.Fprintf(g.stdout, "read:     %d bytes (%s)\n%s\n", len(item.Data), item.MIME, item.Data)
			default:
				sens := privacy.Detect(string(item.Data))
				fmt.Fprintf(g.stdout, "read:     ok, %d bytes (%s), sensitive=%q (use --show to print it)\n", len(item.Data), item.MIME, sens)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&show, "show", false, "print the current clipboard content")
	return cmd
}
