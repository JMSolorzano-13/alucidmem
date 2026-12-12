// Package index maintains the derived SQLite FTS5 cache. It is always
// rebuildable from the record files; never a source of truth.
package index

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// DB wraps the cache connection.
type DB struct {
	SQL *sql.DB
	st  *store.Store
}

const schema = `
CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS recfiles(path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER, id TEXT);
CREATE TABLE IF NOT EXISTS recs(id TEXT PRIMARY KEY, type TEXT, topic TEXT, status TEXT, scope TEXT, owner TEXT,
  tokens INTEGER, path TEXT, created TEXT, last_verified TEXT);
CREATE INDEX IF NOT EXISTS recs_type ON recs(type, status);
CREATE VIRTUAL TABLE IF NOT EXISTS rec_fts USING fts5(id UNINDEXED, topic, body, tokenize='unicode61 remove_diacritics 2');
CREATE TABLE IF NOT EXISTS codefiles(path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER, sha TEXT, lang TEXT, nsyms INTEGER);
CREATE TABLE IF NOT EXISTS symbols(path TEXT, qname TEXT, kind TEXT, sig TEXT, start INTEGER, end INTEGER,
  hash TEXT, lang TEXT, conf TEXT, PRIMARY KEY(path, qname, start));
CREATE INDEX IF NOT EXISTS symbols_name ON symbols(qname);
CREATE TABLE IF NOT EXISTS refs(path TEXT, line INTEGER, name TEXT, enclosing TEXT, kind TEXT,
  PRIMARY KEY(path, line, name, kind)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS refs_name ON refs(name);
`

// Open opens (creating if needed) the cache for a store.
func Open(st *store.Store) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(st.IndexPath()), 0o755); err != nil {
		return nil, fmt.Errorf("index: mkdir: %w", err)
	}
	dsn := "file:" + st.IndexPath() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("index: open: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("index: schema: %w", err)
	}
	return &DB{SQL: db, st: st}, nil
}

// Close closes the cache.
func (d *DB) Close() error { return d.SQL.Close() }

// Reset drops all derived data.
func (d *DB) Reset() error {
	for _, t := range []string{"recfiles", "recs", "rec_fts", "codefiles", "symbols", "refs"} {
		if _, err := d.SQL.Exec("DELETE FROM " + t); err != nil {
			return fmt.Errorf("index: reset %s: %w", t, err)
		}
	}
	return nil
}

// Sync reconciles the cache with record files (incremental by mtime+size).
// It returns counts of added/updated and removed records.
func (d *DB) Sync() (changed, removed int, err error) {
	known := map[string][2]int64{}
	rows, err := d.SQL.Query("SELECT path, mtime, size FROM recfiles")
	if err != nil {
		return 0, 0, fmt.Errorf("index: read recfiles: %w", err)
	}
	for rows.Next() {
		var p string
		var m, sz int64
		if err := rows.Scan(&p, &m, &sz); err != nil {
			rows.Close()
			return 0, 0, fmt.Errorf("index: scan recfiles: %w", err)
		}
		known[p] = [2]int64{m, sz}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, fmt.Errorf("index: recfiles rows: %w", err)
	}
	rows.Close()

	tx, err := d.SQL.Begin()
	if err != nil {
		return 0, 0, fmt.Errorf("index: begin: %w", err)
	}
	defer tx.Rollback()
	seen := map[string]bool{}
	for _, t := range rec.Types {
		entries, err := os.ReadDir(d.st.ContextDir(t))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(d.st.ContextDir(t), e.Name())
			info, err := e.Info()
			if err != nil {
				return 0, 0, fmt.Errorf("index: stat %s: %w", p, err)
			}
			seen[p] = true
			if k, ok := known[p]; ok && k[0] == info.ModTime().UnixNano() && k[1] == info.Size() {
				continue
			}
			r, err := d.st.Load(p)
			if err != nil {
				return 0, 0, err
			}
			if err := upsert(tx, r, info.ModTime().UnixNano(), info.Size()); err != nil {
				return 0, 0, err
			}
			changed++
		}
	}
	for p := range known {
		if seen[p] {
			continue
		}
		if err := deleteByPath(tx, p); err != nil {
			return 0, 0, err
		}
		removed++
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("index: commit: %w", err)
	}
	return changed, removed, nil
}

func upsert(tx *sql.Tx, r *rec.Record, mtime, size int64) error {
	if err := deleteByPath(tx, r.Path); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO recs(id,type,topic,status,scope,owner,tokens,path,created,last_verified) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.Type, r.Topic, r.Status, r.Scope, r.Owner, r.Tokens, r.Path, r.Created, r.LastVerified); err != nil {
		return fmt.Errorf("index: insert rec %s: %w", r.ID, err)
	}
	if _, err := tx.Exec(`INSERT INTO rec_fts(id,topic,body) VALUES(?,?,?)`, r.ID, r.Topic, r.Body); err != nil {
		return fmt.Errorf("index: insert fts %s: %w", r.ID, err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO recfiles(path,mtime,size,id) VALUES(?,?,?,?)`, r.Path, mtime, size, r.ID); err != nil {
		return fmt.Errorf("index: insert recfile %s: %w", r.ID, err)
	}
	return nil
}

func deleteByPath(tx *sql.Tx, path string) error {
	var id sql.NullString
	err := tx.QueryRow(`SELECT id FROM recfiles WHERE path=?`, path).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("index: lookup %s: %w", path, err)
	}
	for _, q := range []string{`DELETE FROM rec_fts WHERE id=?`, `DELETE FROM recs WHERE id=?`} {
		if _, err := tx.Exec(q, id.String); err != nil {
			return fmt.Errorf("index: delete %s: %w", id.String, err)
		}
	}
	if _, err := tx.Exec(`DELETE FROM recfiles WHERE path=?`, path); err != nil {
		return fmt.Errorf("index: delete recfile %s: %w", path, err)
	}
	return nil
}

// Hit is one search result.
type Hit struct {
	ID      string
	Type    string
	Topic   string
	Status  string
	Scope   string
	Tokens  int
	Snippet string
	Score   float64
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}_]{2,}`)

// BuildMatch turns free text into a safe FTS5 query (OR of prefix terms).
func BuildMatch(q string) string {
	words := wordRe.FindAllString(strings.ToLower(q), -1)
	seen := map[string]bool{}
	var parts []string
	for _, w := range words {
		if seen[w] {
			continue
		}
		seen[w] = true
		parts = append(parts, `"`+w+`"*`)
		if len(parts) >= 12 {
			break
		}
	}
	return strings.Join(parts, " OR ")
}

// Search runs a ranked full-text query. types may be nil for all types.
// Superseded and archived records are excluded.
func (d *DB) Search(query string, types []string, limit int) ([]Hit, error) {
	match := BuildMatch(query)
	if match == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	q := `SELECT r.id, r.type, r.topic, r.status, r.scope, r.tokens,
	  snippet(rec_fts, 2, '', '', '...', 20), bm25(rec_fts, 0.0, 4.0, 1.0)
	  FROM rec_fts JOIN recs r ON r.id = rec_fts.id
	  WHERE rec_fts MATCH ? AND r.status IN ('active','stale')`
	args := []any{match}
	if len(types) > 0 {
		q += " AND r.type IN (" + strings.TrimSuffix(strings.Repeat("?,", len(types)), ",") + ")"
		for _, t := range types {
			args = append(args, t)
		}
	}
	q += " ORDER BY bm25(rec_fts, 0.0, 4.0, 1.0) LIMIT ?"
	args = append(args, limit)
	rows, err := d.SQL.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("index: search: %w", err)
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ID, &h.Type, &h.Topic, &h.Status, &h.Scope, &h.Tokens, &h.Snippet, &h.Score); err != nil {
			return nil, fmt.Errorf("index: scan hit: %w", err)
		}
		h.Snippet = strings.Join(strings.Fields(h.Snippet), " ")
		out = append(out, h)
	}
	return out, rows.Err()
}

// Recent lists live records of the given types, newest verification first.
func (d *DB) Recent(types []string, limit int) ([]Hit, error) {
	q := `SELECT id, type, topic, status, scope, tokens FROM recs WHERE status IN ('active','stale')`
	var args []any
	if len(types) > 0 {
		q += " AND type IN (" + strings.TrimSuffix(strings.Repeat("?,", len(types)), ",") + ")"
		for _, t := range types {
			args = append(args, t)
		}
	}
	q += " ORDER BY last_verified DESC, topic ASC, id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := d.SQL.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("index: recent: %w", err)
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ID, &h.Type, &h.Topic, &h.Status, &h.Scope, &h.Tokens); err != nil {
			return nil, fmt.Errorf("index: scan recent: %w", err)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Counts returns record counts by type and status.
func (d *DB) Counts() (map[string]int, error) {
	rows, err := d.SQL.Query(`SELECT type||'/'||status, COUNT(*) FROM recs GROUP BY 1`)
	if err != nil {
		return nil, fmt.Errorf("index: counts: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, fmt.Errorf("index: scan counts: %w", err)
		}
		out[k] = n
	}
	return out, rows.Err()
}
