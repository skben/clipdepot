package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchdPlist(t *testing.T) {
	s := launchdPlist("/Users/a b/.local/bin/clipdepot", "/Users/a b/Library/Application Support/clipdepot/daemon.log")
	for _, want := range []string{"<string>" + launchdLabel + "</string>", "<string>/Users/a b/.local/bin/clipdepot</string>", "<string>--foreground</string>"} {
		if !strings.Contains(s, want) {
			t.Fatalf("plist missing %q", want)
		}
	}
	if s := launchdPlist("/x/<&>", "/l"); !strings.Contains(s, "/x/&lt;&amp;&gt;") {
		t.Fatal("path not XML-escaped")
	}
	if _, err := exec.LookPath("plutil"); err != nil {
		t.Skip("plutil not available")
	}
	p := filepath.Join(t.TempDir(), "a.plist")
	os.WriteFile(p, []byte(s), 0o644)
	if out, err := exec.Command("plutil", "-lint", p).CombinedOutput(); err != nil {
		t.Fatalf("plutil: %v: %s", err, out)
	}
}
