package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"clipdepot/internal/content"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "sub", "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func add(t *testing.T, s *Store, text string, dedup string) (int64, bool) {
	t.Helper()
	b := []byte(text)
	id, created, err := s.Insert(context.Background(), NewClip{
		Content: b, Text: &text, ContentType: content.Classify(text), MIME: "text/plain;charset=utf-8", Hash: content.Hash(b),
	}, dedup)
	if err != nil {
		t.Fatal(err)
	}
	return id, created
}

func TestPermissionsAndReopen(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "data", "c.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	add(t, s, "hello world", DedupConsecutive)
	s.Close()
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(p)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("db perm = %v", fi.Mode().Perm())
		}
		di, _ := os.Stat(filepath.Dir(p))
		if di.Mode().Perm() != 0o700 {
			t.Errorf("dir perm = %v", di.Mode().Perm())
		}
	}
	s2, err := Open(p) // migrations must be idempotent; data survives restart
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	clips, total, err := s2.List(context.Background(), Filter{})
	if err != nil || total != 1 || clips[0].Text() != "hello world" {
		t.Fatalf("after reopen: %v %d %v", clips, total, err)
	}
}

func TestDedup(t *testing.T) {
	s := open(t)
	a, _ := add(t, s, "a", DedupConsecutive)
	if id, created := add(t, s, "a", DedupConsecutive); created || id != a {
		t.Fatal("consecutive duplicate created a row")
	}
	add(t, s, "b", DedupConsecutive)
	if _, created := add(t, s, "a", DedupConsecutive); !created {
		t.Fatal("non-consecutive duplicate should be new under consecutive mode")
	}
	if id, created := add(t, s, "b", DedupGlobal); created {
		t.Fatalf("global dedup created row %d", id)
	}
	latest, _ := s.Latest(context.Background(), Filter{})
	if latest.Text() != "b" {
		t.Fatalf("global dedup should move b to top, got %q", latest.Text())
	}
	if _, created := add(t, s, "b", DedupOff); !created {
		t.Fatal("dedup off must always insert")
	}
}

func TestSearch(t *testing.T) {
	s := open(t)
	add(t, s, "run the database migration tonight", DedupOff)
	add(t, s, "SELECT * FROM users;", DedupOff)
	add(t, s, "Perché è così", DedupOff)
	ctx := context.Background()
	cases := map[string]int{
		"database migration":   1,
		`"database migration"`: 1,
		`"migration database"`: 0,
		"migr":                 1, // prefix
		"users":                1,
		"perche":               1, // diacritics removed
		"database-migration":   1, // punctuation must not break FTS syntax
		`foo:"bar`:             0,
		"AND OR NOT":           0,
	}
	for q, want := range cases {
		got, total, err := s.Search(ctx, q, Filter{})
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if len(got) != want || total != want {
			t.Errorf("%q: got %d (total %d), want %d", q, len(got), total, want)
		}
	}
}

func TestSensitiveHidden(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	txt := "secret token value"
	b := []byte(txt)
	id, _, err := s.Insert(ctx, NewClip{Content: b, Text: &txt, ContentType: "text", MIME: "text/plain", Hash: content.Hash(b), Sensitive: true}, DedupOff)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, id, false); !errors.Is(err, ErrNotFound) {
		t.Fatal("sensitive clip visible without opt-in")
	}
	if got, _, _ := s.Search(ctx, "secret", Filter{}); len(got) != 0 {
		t.Fatal("sensitive clip in search")
	}
	if got, _, _ := s.List(ctx, Filter{IncludeSensitive: true}); len(got) != 1 {
		t.Fatal("include sensitive should show it")
	}
}

func TestFilterSinceTypeFavorites(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	old := "old"
	ob := []byte(old)
	if _, _, err := s.Insert(ctx, NewClip{Content: ob, Text: &old, ContentType: "text", MIME: "text/plain", Hash: content.Hash(ob), At: time.Now().Add(-48 * time.Hour)}, DedupOff); err != nil {
		t.Fatal(err)
	}
	u, _ := add(t, s, "https://example.com/x", DedupOff)
	if got, _, _ := s.List(ctx, Filter{Since: time.Now().Add(-time.Hour)}); len(got) != 1 {
		t.Fatalf("since: %d", len(got))
	}
	if got, _, _ := s.List(ctx, Filter{Type: "url"}); len(got) != 1 || got[0].ID != u {
		t.Fatal("type filter")
	}
	if err := s.SetFavorite(ctx, u, true); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.List(ctx, Filter{FavoritesOnly: true}); len(got) != 1 {
		t.Fatal("favorites filter")
	}
	if err := s.SetFavorite(ctx, 9999, true); !errors.Is(err, ErrNotFound) {
		t.Fatal("favorite on missing id should be not found")
	}
}

func TestPruneKeepsFavorites(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	first, _ := add(t, s, "keep me", DedupOff)
	s.SetFavorite(ctx, first, true)
	for _, x := range []string{"1", "2", "3", "4"} {
		add(t, s, x, DedupOff)
	}
	n, err := s.Prune(ctx, 2, 0)
	if err != nil || n != 2 {
		t.Fatalf("prune: %d %v", n, err)
	}
	if _, err := s.Get(ctx, first, false); err != nil {
		t.Fatal("favorite pruned")
	}
	_, total, _ := s.List(ctx, Filter{})
	if total != 3 {
		t.Fatalf("total %d", total)
	}
}

// TestDeleteLeavesNoResidue checks that deleted content is gone from the database files.
func TestDeleteLeavesNoResidue(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		add(t, s, "filler clip number "+string(rune('a'+i%26)), DedupOff)
	}
	marker := "ZQXJ-unique-marker-7f3a9c-should-vanish"
	id, _ := add(t, s, marker+" with extra words", DedupOff)
	clearID, _ := add(t, s, "clearable "+marker+"-two", DedupOff)
	if _, err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, clearID, false); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Clear(ctx, true); err != nil || n == 0 {
		t.Fatalf("clear: %d %v", n, err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(s.Path() + suffix)
		if err != nil {
			continue
		}
		if bytes.Contains(data, []byte("ZQXJ-unique-marker")) {
			t.Errorf("deleted content still present in %s", filepath.Base(s.Path()+suffix))
		}
	}
}

func TestStats(t *testing.T) {
	s := open(t)
	add(t, s, "a", DedupOff)
	add(t, s, "https://x.org", DedupOff)
	st, err := s.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Items != 2 || st.Types["url"] != 1 || st.First == nil || st.DBBytes == 0 {
		t.Fatalf("%+v", st)
	}
}
