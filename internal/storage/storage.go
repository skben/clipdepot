// Package storage persists clips in SQLite with FTS5 search.
package storage

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"

	"clipdepot/internal/paths"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// TimeFormat is fixed-width so lexical order equals chronological order.
const TimeFormat = "2006-01-02T15:04:05.000000Z"

// ErrNotFound is returned when a clip id does not exist (or is hidden).
var ErrNotFound = errors.New("clip not found")

// Clip is a stored clipboard item.
type Clip struct {
	ID                int64
	Content           []byte
	ContentText       *string
	ContentType       string
	MIME              string
	ContentHash       string
	SourceApplication *string
	SourceHint        *string
	CreatedAt         time.Time
	LastSeenAt        time.Time
	SizeBytes         int64
	IsFavorite        bool
	IsSensitive       bool
}

// Text returns the text content or "" for binary clips.
func (c *Clip) Text() string {
	if c.ContentText == nil {
		return ""
	}
	return *c.ContentText
}

// Store wraps the SQLite database.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens (creating if needed) the database at path and applies migrations.
func Open(path string) (*Store, error) {
	if err := paths.EnsureDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create database: %w", err)
		}
		if f != nil {
			f.Close()
		}
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, 0o600)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=secure_delete(on)&_pragma=foreign_keys(on)&_txlock=immediate"
	db, err := driver.Open(dsn, fts5.Register)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, path: path}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Path returns the database file path.
func (s *Store) Path() string { return s.path }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("migrations table: %w", err)
	}
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		v, err := strconv.Atoi(strings.SplitN(e.Name(), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("bad migration name %s", e.Name())
		}
		var n int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, v).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		body, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// Re-check inside the write transaction: another process may have migrated.
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, v).Scan(&n); err != nil {
			tx.Rollback()
			return err
		}
		if n > 0 {
			tx.Rollback()
			continue
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, v, now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(TimeFormat) }

func fmtTime(t time.Time) string { return t.UTC().Format(TimeFormat) }

// NewClip is the input for Insert.
type NewClip struct {
	Content     []byte
	Text        *string
	ContentType string
	MIME        string
	Hash        string
	SourceApp   string
	SourceHint  string
	Sensitive   bool
	At          time.Time
}

// Dedup modes.
const (
	DedupOff         = "off"
	DedupConsecutive = "consecutive"
	DedupGlobal      = "global"
)

// Insert stores a clip, applying deduplication. It returns the clip id and whether a new row was created.
func (s *Store) Insert(ctx context.Context, c NewClip, dedup string) (int64, bool, error) {
	at := c.At
	if at.IsZero() {
		at = time.Now()
	}
	ts := fmtTime(at)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()

	var dupID int64
	switch dedup {
	case DedupConsecutive:
		var id int64
		var h string
		err := tx.QueryRowContext(ctx, `SELECT id, content_hash FROM clips ORDER BY last_seen_at DESC, id DESC LIMIT 1`).Scan(&id, &h)
		if err == nil && h == c.Hash {
			dupID = id
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
	case DedupGlobal:
		err := tx.QueryRowContext(ctx, `SELECT id FROM clips WHERE content_hash = ? ORDER BY id DESC LIMIT 1`, c.Hash).Scan(&dupID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
	}
	if dupID != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE clips SET last_seen_at = ? WHERE id = ?`, ts, dupID); err != nil {
			return 0, false, err
		}
		return dupID, false, tx.Commit()
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO clips
		(content, content_text, content_type, mime, content_hash, source_application, source_hint, created_at, last_seen_at, size_bytes, is_sensitive)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Content, c.Text, c.ContentType, c.MIME, c.Hash, nullStr(c.SourceApp), nullStr(c.SourceHint), ts, ts, len(c.Content), c.Sensitive)
	if err != nil {
		return 0, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	return id, true, tx.Commit()
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Filter selects clips for List and Search.
type Filter struct {
	Limit            int
	Offset           int
	Type             string
	Since            time.Time
	FavoritesOnly    bool
	IncludeSensitive bool
	Types            []string // restrict to these types (MCP allowed_types)
}

func (f Filter) where(alias string) (string, []any) {
	var conds []string
	var args []any
	col := func(c string) string { return alias + c }
	if !f.IncludeSensitive {
		conds = append(conds, col("is_sensitive")+" = 0")
	}
	if f.Type != "" {
		conds = append(conds, col("content_type")+" = ?")
		args = append(args, f.Type)
	}
	if len(f.Types) > 0 {
		conds = append(conds, col("content_type")+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(f.Types)), ",")+")")
		for _, t := range f.Types {
			args = append(args, t)
		}
	}
	if !f.Since.IsZero() {
		conds = append(conds, col("last_seen_at")+" >= ?")
		args = append(args, fmtTime(f.Since))
	}
	if f.FavoritesOnly {
		conds = append(conds, col("is_favorite")+" = 1")
	}
	if len(conds) == 0 {
		return "1=1", nil
	}
	return strings.Join(conds, " AND "), args
}

const cols = `c.id, c.content, c.content_text, c.content_type, c.mime, c.content_hash, c.source_application, c.source_hint, c.created_at, c.last_seen_at, c.size_bytes, c.is_favorite, c.is_sensitive`

// List returns clips newest first, plus the total number matching the filter.
func (s *Store) List(ctx context.Context, f Filter) ([]Clip, int, error) {
	where, args := f.where("c.")
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM clips c WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + cols + ` FROM clips c WHERE ` + where + ` ORDER BY c.last_seen_at DESC, c.id DESC LIMIT ? OFFSET ?`
	clips, err := s.query(ctx, q, append(args, limit(f.Limit), f.Offset)...)
	return clips, total, err
}

// Search runs a full-text query. Bare words match as prefixes; "quoted phrases" match exactly.
func (s *Store) Search(ctx context.Context, query string, f Filter) ([]Clip, int, error) {
	match := BuildMatch(query)
	if match == "" {
		return nil, 0, fmt.Errorf("empty search query")
	}
	where, args := f.where("c.")
	base := ` FROM clips_fts JOIN clips c ON c.id = clips_fts.rowid WHERE clips_fts MATCH ? AND ` + where
	all := append([]any{match}, args...)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+base, all...).Scan(&total); err != nil {
		return nil, 0, err
	}
	clips, err := s.query(ctx, `SELECT `+cols+base+` ORDER BY c.last_seen_at DESC, c.id DESC LIMIT ? OFFSET ?`, append(all, limit(f.Limit), f.Offset)...)
	return clips, total, err
}

func limit(n int) int {
	if n <= 0 {
		return 20
	}
	return n
}

// BuildMatch converts user input into a safe FTS5 MATCH expression.
func BuildMatch(q string) string {
	var terms []string
	q = strings.TrimSpace(q)
	for len(q) > 0 {
		if q[0] == '"' {
			end := strings.IndexByte(q[1:], '"')
			var phrase string
			if end < 0 {
				phrase, q = q[1:], ""
			} else {
				phrase, q = q[1:end+1], q[end+2:]
			}
			if p := strings.TrimSpace(phrase); p != "" {
				terms = append(terms, quote(p))
			}
		} else {
			i := strings.IndexAny(q, " \t\n\"")
			var word string
			if i < 0 {
				word, q = q, ""
			} else {
				word, q = q[:i], q[i:]
			}
			word = strings.TrimRight(word, "*")
			if word != "" {
				terms = append(terms, quote(word)+"*")
			}
		}
		q = strings.TrimLeft(q, " \t\n")
	}
	return strings.Join(terms, " ")
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Get returns one clip. Sensitive clips are hidden unless includeSensitive.
func (s *Store) Get(ctx context.Context, id int64, includeSensitive bool) (*Clip, error) {
	q := `SELECT ` + cols + ` FROM clips c WHERE c.id = ?`
	if !includeSensitive {
		q += ` AND c.is_sensitive = 0`
	}
	clips, err := s.query(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if len(clips) == 0 {
		return nil, ErrNotFound
	}
	return &clips[0], nil
}

// Latest returns the most recent clip matching f.
func (s *Store) Latest(ctx context.Context, f Filter) (*Clip, error) {
	f.Limit, f.Offset = 1, 0
	clips, _, err := s.List(ctx, f)
	if err != nil {
		return nil, err
	}
	if len(clips) == 0 {
		return nil, ErrNotFound
	}
	return &clips[0], nil
}

func (s *Store) query(ctx context.Context, q string, args ...any) ([]Clip, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Clip
	for rows.Next() {
		var c Clip
		var text, src, hint sql.NullString
		var created, seen string
		if err := rows.Scan(&c.ID, &c.Content, &text, &c.ContentType, &c.MIME, &c.ContentHash, &src, &hint, &created, &seen, &c.SizeBytes, &c.IsFavorite, &c.IsSensitive); err != nil {
			return nil, err
		}
		if text.Valid {
			c.ContentText = &text.String
		}
		if src.Valid {
			c.SourceApplication = &src.String
		}
		if hint.Valid {
			c.SourceHint = &hint.String
		}
		c.CreatedAt, _ = time.Parse(TimeFormat, created)
		c.LastSeenAt, _ = time.Parse(TimeFormat, seen)
		out = append(out, c)
	}
	return out, rows.Err()
}

// Touch marks a clip as just used (moves it to the top).
func (s *Store) Touch(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE clips SET last_seen_at = ? WHERE id = ?`, now(), id)
	if err != nil {
		return err
	}
	return mustAffect(res)
}

// SetFavorite sets or clears the favorite flag.
func (s *Store) SetFavorite(ctx context.Context, id int64, fav bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE clips SET is_favorite = ? WHERE id = ?`, fav, id)
	if err != nil {
		return err
	}
	return mustAffect(res)
}

func mustAffect(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete permanently removes clips. It returns how many were deleted.
func (s *Store) Delete(ctx context.Context, ids ...int64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n := 0
	for _, id := range ids {
		res, err := tx.ExecContext(ctx, `DELETE FROM clips WHERE id = ?`, id)
		if err != nil {
			return 0, err
		}
		k, _ := res.RowsAffected()
		n += int(k)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if n > 0 {
		s.scrub(ctx, false)
	}
	return n, nil
}

// Clear deletes all clips (favorites only if includeFavorites) and vacuums.
func (s *Store) Clear(ctx context.Context, includeFavorites bool) (int, error) {
	q := `DELETE FROM clips WHERE is_favorite = 0`
	if includeFavorites {
		q = `DELETE FROM clips`
	}
	res, err := s.db.ExecContext(ctx, q)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	s.scrub(ctx, true)
	return int(n), nil
}

// Prune applies retention: drops non-favorite clips older than maxAge (if > 0)
// and keeps at most maxItems non-favorite clips.
func (s *Store) Prune(ctx context.Context, maxItems int, maxAge time.Duration) (int, error) {
	total := 0
	if maxAge > 0 {
		res, err := s.db.ExecContext(ctx, `DELETE FROM clips WHERE is_favorite = 0 AND last_seen_at < ?`, fmtTime(time.Now().Add(-maxAge)))
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	if maxItems > 0 {
		res, err := s.db.ExecContext(ctx, `DELETE FROM clips WHERE id IN (
			SELECT id FROM clips WHERE is_favorite = 0 ORDER BY last_seen_at DESC, id DESC LIMIT -1 OFFSET ?)`, maxItems)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += int(n)
	}
	if total > 0 {
		s.scrub(ctx, false)
	}
	return total, nil
}

// scrub removes residual copies of deleted data: FTS segments, WAL frames and, optionally, free pages.
func (s *Store) scrub(ctx context.Context, vacuum bool) {
	_, _ = s.db.ExecContext(ctx, `INSERT INTO clips_fts(clips_fts) VALUES ('optimize')`)
	if vacuum {
		_, _ = s.db.ExecContext(ctx, `VACUUM`)
	}
	_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
}

// Stats summarizes the history.
type Stats struct {
	Items     int            `json:"items"`
	Favorites int            `json:"favorites"`
	Sensitive int            `json:"sensitive"`
	Bytes     int64          `json:"content_bytes"`
	DBBytes   int64          `json:"db_file_bytes"`
	Types     map[string]int `json:"types"`
	First     *time.Time     `json:"first_at"`
	Last      *time.Time     `json:"last_at"`
}

// Stats computes statistics. Sensitive clips are counted but not otherwise described.
func (s *Store) Stats(ctx context.Context) (*Stats, error) {
	st := &Stats{Types: map[string]int{}}
	var first, last sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(is_favorite),0), COALESCE(SUM(is_sensitive),0), COALESCE(SUM(size_bytes),0), MIN(created_at), MAX(last_seen_at) FROM clips`).
		Scan(&st.Items, &st.Favorites, &st.Sensitive, &st.Bytes, &first, &last)
	if err != nil {
		return nil, err
	}
	if first.Valid {
		t, _ := time.Parse(TimeFormat, first.String)
		st.First = &t
	}
	if last.Valid {
		t, _ := time.Parse(TimeFormat, last.String)
		st.Last = &t
	}
	rows, err := s.db.QueryContext(ctx, `SELECT content_type, COUNT(*) FROM clips GROUP BY content_type`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var n int
		if err := rows.Scan(&t, &n); err != nil {
			return nil, err
		}
		st.Types[t] = n
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if fi, err := os.Stat(s.path + suffix); err == nil {
			st.DBBytes += fi.Size()
		}
	}
	return st, rows.Err()
}
