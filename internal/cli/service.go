package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"clipdepot/internal/output"
)

func printYAML(w io.Writer, v any) error {
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	defer enc.Close()
	return enc.Encode(v)
}

const unitName = "clipdepot.service"

func unitFile(exe, target string) string {
	return fmt.Sprintf(`[Unit]
Description=clipdepot clipboard history daemon
After=%[2]s
PartOf=%[2]s

[Service]
ExecStart=%[1]q start --foreground
Restart=on-failure
RestartSec=5

[Install]
WantedBy=%[2]s
`, exe, target)
}

func cmdService(g *globals) *cobra.Command {
	cmd := &cobra.Command{Use: "service", Short: "Install or remove automatic start at login (Linux: systemd --user, macOS: LaunchAgent)"}
	unitPath := func() (string, error) {
		d, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(d, "systemd", "user", unitName), nil
	}
	systemctl := func(args ...string) error {
		out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	cmd.AddCommand(&cobra.Command{
		Use: "install", Short: "Start clipdepot now and at every login", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch runtime.GOOS {
			case "darwin":
				return installLaunchd(cmd.Context(), g.stdout)
			case "linux":
			default:
				return output.Errorf(output.CodeUnsupported, "service install is only implemented for Linux (systemd) and macOS (launchd) so far")
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			exe, _ = filepath.EvalSymlinks(exe)
			// Desktops reach graphical-session.target; some (e.g. ChromeOS Crostini) only default.target.
			target := "default.target"
			if exec.Command("systemctl", "--user", "is-active", "--quiet", "graphical-session.target").Run() == nil {
				target = "graphical-session.target"
			}
			p, err := unitPath()
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(unitFile(exe, target)), 0o644); err != nil {
				return err
			}
			// Stop a manually started daemon so systemd can own the lock.
			_, _ = viaDaemon(cmd.Context(), "shutdown", nil, nil)
			for _, a := range [][]string{{"daemon-reload"}, {"enable", "--now", unitName}} {
				if err := systemctl(a...); err != nil {
					return err
				}
			}
			fmt.Fprintf(g.stdout, "installed %s (WantedBy=%s) and started it\n", p, target)
			return nil
		},
	}, &cobra.Command{
		Use: "uninstall", Short: "Stop clipdepot and remove the automatic start at login", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			switch runtime.GOOS {
			case "darwin":
				return uninstallLaunchd(g.stdout)
			case "linux":
			default:
				return output.Errorf(output.CodeUnsupported, "service uninstall is only implemented for Linux (systemd) and macOS (launchd) so far")
			}
			p, err := unitPath()
			if err != nil {
				return err
			}
			_ = systemctl("disable", "--now", unitName)
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return err
			}
			_ = systemctl("daemon-reload")
			fmt.Fprintf(g.stdout, "removed %s\n", p)
			return nil
		},
	})
	return cmd
}
