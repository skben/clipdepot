package privacy

import "testing"

func TestDetect(t *testing.T) {
	sensitive := map[string]string{
		"AKIAIOSFODNN7EXAMPLE":                                 "aws_access_key",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789":             "github_token",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nabc":             "private_key",
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz":              "anthropic_key",
		"xoxb-1234567890-abcdefghij":                           "slack_token",
		"password: hunter2hunter2":                             "password_assignment",
		"4111 1111 1111 1111":                                  "credit_card",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abcdefghijk": "jwt",
		"Xk9#mQ2$vL7@pR4!nT8&wZ":                               "high_entropy",
	}
	for in, want := range sensitive {
		if got := Detect(in); got != want {
			t.Errorf("Detect(%q) = %q, want %q", in, got, want)
		}
	}
	safe := []string{
		"hello world",
		"SELECT * FROM users WHERE id = 42;",
		"https://example.com/some/long/path?with=query&and=more",
		"4111 1111 1111 1112", // fails Luhn
		"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", // sha256 hex
		"git commit -m 'fix the database migration'",
		"/home/user/projects/clipdepot/internal/storage/storage.go",
	}
	for _, in := range safe {
		if got := Detect(in); got != "" {
			t.Errorf("Detect(%q) = %q, want none", in, got)
		}
	}
}

func TestHints(t *testing.T) {
	if h := HintsIn([]string{"UTF8_STRING", "x-kde-passwordManagerHint"}); len(h) != 1 {
		t.Fatal(h)
	}
	if h := HintsIn([]string{"UTF8_STRING", "TARGETS"}); len(h) != 0 {
		t.Fatal(h)
	}
}

func TestPolicy(t *testing.T) {
	p, err := NewPolicy([]string{"KeePassXC"}, []string{`^tmp-`}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		text, app string
		store     bool
		reason    string
	}{
		{"ok", "", true, ""},
		{"ok", "org.keepassxc.KeePassXC", false, "excluded_app"},
		{"tmp-123", "", false, "excluded_pattern"},
		{"AKIAIOSFODNN7EXAMPLE", "", false, "aws_access_key"},
	}
	for _, c := range cases {
		d := p.Evaluate(c.text, c.app)
		if d.Store != c.store || d.Reason != c.reason {
			t.Errorf("%q/%q: %+v", c.text, c.app, d)
		}
	}
	p.StoreSensitive = true
	if d := p.Evaluate("AKIAIOSFODNN7EXAMPLE", ""); !d.Store || !d.Sensitive {
		t.Errorf("store_sensitive: %+v", d)
	}
}
