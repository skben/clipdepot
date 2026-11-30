// Package content classifies clipboard text and builds previews.
package content

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Hash returns the hex SHA-256 of data.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var codeKeywords = regexp.MustCompile(`(?m)(^\s*(func|def|class|import|package|from|return|const|let|var|if|for|while|switch|case|public|private|static|#include|SELECT|INSERT|UPDATE|DELETE|CREATE|ALTER)\b)|(=>|->|:=|==|!=|&&|\|\||\+\+|::)|(^\s*[}\])];?\s*$)|(;\s*$)`)

// Classify returns "url", "code" or "text" for UTF-8 text.
func Classify(text string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return "text"
	}
	if !strings.ContainsAny(t, " \t\r\n") && isURL(t) {
		return "url"
	}
	lines := strings.Split(t, "\n")
	score := 0
	indented := 0
	for _, l := range lines {
		if codeKeywords.MatchString(l) {
			score++
		}
		if strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "    ") {
			indented++
		}
	}
	braces := strings.Count(t, "{") + strings.Count(t, "}") + strings.Count(t, ";")
	switch {
	case len(lines) == 1 && score >= 1 && (braces > 0 || strings.ContainsAny(t, "()=")):
		return "code"
	case len(lines) > 1 && (score*3 >= len(lines) || (indented > 0 && score > 0) || braces >= len(lines)):
		return "code"
	}
	return "text"
}

func isURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" && u.Scheme != "file" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ftp", "file":
		return true
	}
	return false
}

// Preview returns at most n runes of text on a single line, with newlines shown as ⏎.
func Preview(text string, n int) string {
	text = strings.TrimSpace(text)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\n", "⏎")
	text = strings.ReplaceAll(text, "\t", " ")
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	r := []rune(text)
	return string(r[:n-1]) + "…"
}

// Truncate returns at most n runes of text, keeping newlines, and whether it was cut.
func Truncate(text string, n int) (string, bool) {
	if utf8.RuneCountInString(text) <= n {
		return text, false
	}
	r := []rune(text)
	return string(r[:n]), true
}
