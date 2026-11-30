package content

import "testing"

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"https://example.com/a?b=c":                  "url",
		"file:///etc/hosts":                          "url",
		"example.com":                                "text",
		"hello there, how are you?":                  "text",
		"SELECT * FROM users WHERE id = 1;":          "code",
		"func main() {\n\tfmt.Println(\"hi\")\n}":    "code",
		"def f(x):\n    return x * 2":                "code",
		"Dear team,\nthe meeting is moved to 3pm.\n": "text",
		"x := 42": "code",
	}
	for in, want := range cases {
		if got := Classify(in); got != want {
			t.Errorf("Classify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPreviewTruncate(t *testing.T) {
	if p := Preview("a\nb\tc", 80); p != "a⏎b c" {
		t.Errorf("%q", p)
	}
	if p := Preview("àèìòùàèìòù", 5); p != "àèìò…" {
		t.Errorf("%q", p)
	}
	if s, cut := Truncate("abcdef", 3); s != "abc" || !cut {
		t.Errorf("%q %v", s, cut)
	}
	if Hash([]byte("a")) != "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb" {
		t.Error("hash")
	}
}
