package cli

import (
	"context"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// macOS login service: a per-user LaunchAgent (SPEC §3.2).
const launchdLabel = "com.clipdepot.daemon"

func launchdPlist(exe, logPath string) string {
	e, l := html.EscapeString(exe), html.EscapeString(logPath)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>start</string>
		<string>--foreground</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>5</integer>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, launchdLabel, e, l, l)
}

func launchdPlistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
}

func launchctl(args ...string) error {
	out, err := exec.Command("launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func launchdDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func installLaunchd(ctx context.Context, w io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.EvalSymlinks(exe)
	logPath, err := daemonLogPath()
	if err != nil {
		return err
	}
	p, err := launchdPlistPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(launchdPlist(exe, logPath)), 0o644); err != nil {
		return err
	}
	// Stop a manually started daemon so launchd can own the lock, and drop an older copy of the agent.
	_, _ = viaDaemon(ctx, "shutdown", nil, nil)
	_ = launchctl("bootout", launchdDomain()+"/"+launchdLabel)
	if err := launchctl("bootstrap", launchdDomain(), p); err != nil {
		return err
	}
	fmt.Fprintf(w, "installed %s and started it (runs at every login)\n", p)
	return nil
}

func uninstallLaunchd(w io.Writer) error {
	p, err := launchdPlistPath()
	if err != nil {
		return err
	}
	_ = launchctl("bootout", launchdDomain()+"/"+launchdLabel)
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	fmt.Fprintf(w, "removed %s\n", p)
	return nil
}
