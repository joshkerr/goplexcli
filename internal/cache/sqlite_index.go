package cache

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/joshkerr/goplexcli/internal/config"
	"github.com/joshkerr/goplexcli/internal/plex"
	_ "modernc.org/sqlite"
)

// SQLiteIndex is an optional indexed SQLite + FTS5 sidecar (`media.db`)
// alongside `media.json`. It keeps `media.json` 100% backwards-compatible for
// LAN sync and legacy callers while enabling fast indexed queries (by type,
// show, genre, added_at) and full-text search across titles, directors, cast,
// genres, and summaries without scanning 300k+ structs in RAM.
type SQLiteIndex struct {
	mu sync.RWMutex
	db *sql.DB
}

// GetSQLitePath returns the default path for the SQLite library index.
func GetSQLitePath() (string, error) {
	cacheDir, err := config.GetCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cacheDir, "media.db"), nil
}

// OpenDefaultSQLiteIndex opens (or creates) `media.db` in the cache directory.
func OpenDefaultSQLiteIndex() (*SQLiteIndex, error) {
	path, err := GetSQLitePath()
	if err != nil {
		return nil, err
	}
	return OpenSQLiteIndex(path)
}

// OpenSQLiteIndex opens (or creates) a SQLite + FTS5 library index at dbPath.
func OpenSQLiteIndex(dbPath string) (*SQLiteIndex, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if err := initSQLiteSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLiteIndex{db: db}, nil
}

func initSQLiteSchema(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS media_items (
	id TEXT PRIMARY KEY,
	key TEXT NOT NULL,
	server_name TEXT NOT NULL,
	type TEXT NOT NULL,
	title TEXT NOT NULL,
	parent_title TEXT NOT NULL,
	year INTEGER NOT NULL DEFAULT 0,
	rating REAL NOT NULL DEFAULT 0,
	added_at INTEGER NOT NULL DEFAULT 0,
	genre TEXT NOT NULL DEFAULT '',
	director TEXT NOT NULL DEFAULT '',
	cast_names TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	payload BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_media_type_added ON media_items(type, added_at DESC);
CREATE INDEX IF NOT EXISTS idx_media_parent_title ON media_items(parent_title) WHERE parent_title != '';
CREATE INDEX IF NOT EXISTS idx_media_genre ON media_items(genre) WHERE genre != '';
CREATE VIRTUAL TABLE IF NOT EXISTS media_fts USING fts5(
	id UNINDEXED,
	title,
	parent_title,
	director,
	cast_names,
	genre,
	summary,
	tokenize = 'unicode61 remove_diacritics 2'
);
`
	_, err := db.Exec(schema)
	return err
}

// Close closes the underlying SQLite database handle.
func (s *SQLiteIndex) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// SyncFromCache atomically synchronizes the SQLite + FTS5 index with c.
func (s *SQLiteIndex) SyncFromCache(c *Cache) error {
	if c == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("sqlite index is closed")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM media_items; DELETE FROM media_fts;`); err != nil {
		return err
	}

	stmtItem, err := tx.Prepare(`
INSERT OR REPLACE INTO media_items
	(id, key, server_name, type, title, parent_title, year, rating, added_at, genre, director, cast_names, summary, payload)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtItem.Close()

	stmtFTS, err := tx.Prepare(`
INSERT INTO media_fts (id, title, parent_title, director, cast_names, genre, summary)
VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtFTS.Close()

	seen := make(map[string]struct{}, len(c.Media))
	for i := range c.Media {
		m := &c.Media[i]
		id := m.ServerName + m.Key
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		payload, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if _, err := stmtItem.Exec(
			id, m.Key, m.ServerName, m.Type, m.Title, m.ParentTitle,
			m.Year, m.Rating, m.AddedAt, m.Genre, m.Director, m.Cast, m.Summary, payload,
		); err != nil {
			return err
		}
		if _, err := stmtFTS.Exec(id, m.Title, m.ParentTitle, m.Director, m.Cast, m.Genre, m.Summary); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// Count returns the total number of indexed items.
func (s *SQLiteIndex) Count() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0, fmt.Errorf("sqlite index is closed")
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM media_items`).Scan(&n)
	return n, err
}

// buildFTSQuery sanitizes a user search string into a safe FTS5 prefix MATCH
// expression (e.g. `dune part` -> `"dune"* "part"*`) so punctuation cannot cause
// SQLite FTS syntax errors.
func buildFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, "")
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			continue
		}
		terms = append(terms, `"`+cleaned+`"*`)
	}
	return strings.Join(terms, " ")
}

// SearchFTS runs a ranked FTS5 search over title, show name, director, cast,
// genre, and summary, returning up to limit matching items.
func (s *SQLiteIndex) SearchFTS(query string, limit int) ([]plex.MediaItem, error) {
	ftsQuery := buildFTSQuery(query)
	if ftsQuery == "" {
		return []plex.MediaItem{}, nil
	}
	if limit <= 0 {
		limit = 50
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, fmt.Errorf("sqlite index is closed")
	}

	rows, err := s.db.Query(`
SELECT m.payload
FROM media_fts f
JOIN media_items m ON m.id = f.id
WHERE media_fts MATCH ?
ORDER BY bm25(media_fts, 0.0, 6.0, 5.0, 3.0, 2.5, 2.0, 1.0)
LIMIT ?`, ftsQuery, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	return scanMediaPayloads(rows)
}

// EpisodesByShow returns all indexed episodes for a show ordered by season and
// episode number using the parent_title index.
func (s *SQLiteIndex) EpisodesByShow(parentTitle string) ([]plex.MediaItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, fmt.Errorf("sqlite index is closed")
	}
	rows, err := s.db.Query(`
SELECT payload FROM media_items
WHERE type = 'episode' AND parent_title = ?
ORDER BY added_at DESC`, parentTitle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMediaPayloads(rows)
}

// RecentMovies returns up to limit newest movies ordered by added_at DESC
// using the composite (type, added_at) index.
func (s *SQLiteIndex) RecentMovies(limit int) ([]plex.MediaItem, error) {
	if limit <= 0 {
		limit = 60
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, fmt.Errorf("sqlite index is closed")
	}
	rows, err := s.db.Query(`
SELECT payload FROM media_items
WHERE type = 'movie'
ORDER BY added_at DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMediaPayloads(rows)
}

func scanMediaPayloads(rows *sql.Rows) ([]plex.MediaItem, error) {
	var out []plex.MediaItem
	for rows.Next() {
		var blob []byte
		if err := rows.Scan(&blob); err != nil {
			return nil, err
		}
		var item plex.MediaItem
		if err := json.Unmarshal(blob, &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		return []plex.MediaItem{}, nil
	}
	return out, nil
}
