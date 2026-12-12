package code

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/JMSolorzano-13/alucidmem/internal/redact"
)

const maxFileBytes = 1 << 20

// layerVersion is stored in meta; when it differs, every file is re-parsed
// once so derived tables added by a newer layer (refs) get filled.
const layerVersion = "2"

const refsSchema = `
CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS refs(path TEXT, line INTEGER, name TEXT, enclosing TEXT, kind TEXT,
  PRIMARY KEY(path, line, name, kind)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS refs_name ON refs(name);
`

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "venv": true, ".venv": true, "__pycache__": true,
	".alucidmem": true, "dist": true, "build": true, "target": true, ".next": true, ".idea": true, ".cache": true,
}

// Coverage reports what an index run saw. Without it, absence claims are unsafe.
type Coverage struct {
	FilesSeen     int
	Parsed        int
	Unchanged     int
	Removed       int
	SkippedLarge  int
	SkippedSecret int
	Errors        []string
	ByLang        map[string]int
	Symbols       int
	Refs          int
}

// Index walks root and refreshes the symbol tables incrementally.
func Index(db *sql.DB, root string) (*Coverage, error) {
	cov := &Coverage{ByLang: map[string]int{}}
	if _, err := db.Exec(refsSchema); err != nil {
		return nil, fmt.Errorf("code: refs schema: %w", err)
	}
	var layer string
	if err := db.QueryRow(`SELECT v FROM meta WHERE k='code_layer'`).Scan(&layer); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("code: read layer: %w", err)
	}
	force := layer != layerVersion
	known := map[string][2]int64{}
	rows, err := db.Query(`SELECT path, mtime, size FROM codefiles`)
	if err != nil {
		return nil, fmt.Errorf("code: read codefiles: %w", err)
	}
	for rows.Next() {
		var p string
		var m, s int64
		if err := rows.Scan(&p, &m, &s); err != nil {
			rows.Close()
			return nil, fmt.Errorf("code: scan codefiles: %w", err)
		}
		known[p] = [2]int64{m, s}
	}
	rows.Close()

	tx, err := db.Begin()
	if err != nil {
		return nil, fmt.Errorf("code: begin: %w", err)
	}
	defer tx.Rollback()
	insRef, err := tx.Prepare(`INSERT OR IGNORE INTO refs(path,line,name,enclosing,kind) VALUES(?,?,?,?,?)`)
	if err != nil {
		return nil, fmt.Errorf("code: prepare refs: %w", err)
	}
	defer insRef.Close()
	seen := map[string]bool{}
	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			cov.Errors = append(cov.Errors, p+": "+err.Error())
			return nil
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") && d.Name() != ".") {
				return filepath.SkipDir
			}
			return nil
		}
		lang := LangOf(p)
		if lang == "" {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if redact.ForbiddenPath(rel) {
			cov.SkippedSecret++
			return nil
		}
		cov.FilesSeen++
		info, ierr := d.Info()
		if ierr != nil {
			cov.Errors = append(cov.Errors, rel+": "+ierr.Error())
			return nil
		}
		if info.Size() > maxFileBytes {
			cov.SkippedLarge++
			return nil
		}
		seen[rel] = true
		cov.ByLang[lang]++
		if k, ok := known[rel]; ok && !force && k[0] == info.ModTime().UnixNano() && k[1] == info.Size() {
			cov.Unchanged++
			return nil
		}
		src, rerr := os.ReadFile(p)
		if rerr != nil {
			cov.Errors = append(cov.Errors, rel+": "+rerr.Error())
			return nil
		}
		syms, xerr := Extract(rel, src)
		if xerr != nil {
			cov.Errors = append(cov.Errors, rel+": parse: "+xerr.Error())
		}
		sum := sha256.Sum256(src)
		refs, rerr2 := ExtractRefs(rel, src, syms)
		if rerr2 != nil {
			cov.Errors = append(cov.Errors, rel+": refs: "+rerr2.Error())
		}
		for _, q := range []string{`DELETE FROM symbols WHERE path=?`, `DELETE FROM refs WHERE path=?`} {
			if _, err := tx.Exec(q, rel); err != nil {
				return fmt.Errorf("code: clear %s: %w", rel, err)
			}
		}
		for _, r := range refs {
			if _, err := insRef.Exec(r.Path, r.Line, r.Name, r.Enclosing, r.Kind); err != nil {
				return fmt.Errorf("code: insert ref %s: %w", r.Name, err)
			}
		}
		for _, s := range syms {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO symbols(path,qname,kind,sig,start,end,hash,lang,conf) VALUES(?,?,?,?,?,?,?,?,?)`,
				s.Path, s.QName, s.Kind, s.Sig, s.Start, s.End, s.Hash, s.Lang, s.Conf); err != nil {
				return fmt.Errorf("code: insert symbol %s: %w", s.QName, err)
			}
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO codefiles(path,mtime,size,sha,lang,nsyms) VALUES(?,?,?,?,?,?)`,
			rel, info.ModTime().UnixNano(), info.Size(), hex.EncodeToString(sum[:])[:12], lang, len(syms)); err != nil {
			return fmt.Errorf("code: insert codefile %s: %w", rel, err)
		}
		cov.Parsed++
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	for p := range known {
		if seen[p] {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM symbols WHERE path=?`, p); err != nil {
			return nil, fmt.Errorf("code: remove symbols %s: %w", p, err)
		}
		if _, err := tx.Exec(`DELETE FROM refs WHERE path=?`, p); err != nil {
			return nil, fmt.Errorf("code: remove refs %s: %w", p, err)
		}
		if _, err := tx.Exec(`DELETE FROM codefiles WHERE path=?`, p); err != nil {
			return nil, fmt.Errorf("code: remove codefile %s: %w", p, err)
		}
		cov.Removed++
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(k,v) VALUES('code_layer',?)`, layerVersion); err != nil {
		return nil, fmt.Errorf("code: write layer: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("code: commit: %w", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM symbols`).Scan(&cov.Symbols); err != nil {
		return nil, fmt.Errorf("code: count symbols: %w", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM refs`).Scan(&cov.Refs); err != nil {
		return nil, fmt.Errorf("code: count refs: %w", err)
	}
	return cov, nil
}

// Outline lists symbols of one file in source order.
func Outline(db *sql.DB, path string) ([]Symbol, error) {
	return query(db, `SELECT path,qname,kind,sig,start,end,hash,lang,conf FROM symbols WHERE path=? ORDER BY start`, path)
}

// Find returns symbols whose qualified name matches the pattern (substring, or
// regexp when pattern is wrapped in slashes: /re/).
func Find(db *sql.DB, pattern string, limit int) ([]Symbol, error) {
	if limit <= 0 {
		limit = 20
	}
	if len(pattern) > 2 && strings.HasPrefix(pattern, "/") && strings.HasSuffix(pattern, "/") {
		re, err := regexp.Compile(pattern[1 : len(pattern)-1])
		if err != nil {
			return nil, fmt.Errorf("code: bad regexp: %w", err)
		}
		all, err := query(db, `SELECT path,qname,kind,sig,start,end,hash,lang,conf FROM symbols ORDER BY path,start`)
		if err != nil {
			return nil, err
		}
		var out []Symbol
		for _, s := range all {
			if re.MatchString(s.QName) {
				out = append(out, s)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(pattern)
	return query(db, `SELECT path,qname,kind,sig,start,end,hash,lang,conf FROM symbols
	  WHERE qname LIKE ? ESCAPE '\' ORDER BY (qname = ?) DESC, length(qname), path LIMIT ?`, "%"+esc+"%", pattern, limit)
}

func query(db *sql.DB, q string, args ...any) ([]Symbol, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("code: query: %w", err)
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.Path, &s.QName, &s.Kind, &s.Sig, &s.Start, &s.End, &s.Hash, &s.Lang, &s.Conf); err != nil {
			return nil, fmt.Errorf("code: scan: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// AnchorState is the result of checking a record anchor against the index.
type AnchorState string

const (
	AnchorOK      AnchorState = "ok"
	AnchorDrift   AnchorState = "drift"
	AnchorMissing AnchorState = "missing"
)

// ResolveAnchor returns the current hash of an anchor (`path#qname` or `path`).
func ResolveAnchor(db *sql.DB, anchor string) (hash string, found bool, err error) {
	path, qn, hasSym := strings.Cut(anchor, "#")
	if hasSym {
		err = db.QueryRow(`SELECT hash FROM symbols WHERE path=? AND qname=? ORDER BY start LIMIT 1`, path, qn).Scan(&hash)
	} else {
		err = db.QueryRow(`SELECT sha FROM codefiles WHERE path=?`, path).Scan(&hash)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("code: resolve anchor: %w", err)
	}
	return hash, true, nil
}

// CheckAnchor compares a stored hash with the current one.
func CheckAnchor(db *sql.DB, anchor, stored string) (AnchorState, error) {
	h, ok, err := ResolveAnchor(db, anchor)
	if err != nil {
		return "", err
	}
	if !ok {
		return AnchorMissing, nil
	}
	if stored != "" && h != stored {
		return AnchorDrift, nil
	}
	return AnchorOK, nil
}

// Languages returns indexed file counts per language.
func Languages(db *sql.DB) (map[string]int, error) {
	rows, err := db.Query(`SELECT lang, COUNT(*) FROM codefiles GROUP BY lang`)
	if err != nil {
		return nil, fmt.Errorf("code: languages: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var l string
		var n int
		if err := rows.Scan(&l, &n); err != nil {
			return nil, fmt.Errorf("code: scan languages: %w", err)
		}
		out[l] = n
	}
	return out, rows.Err()
}

// SortedKeys is a small helper for stable output.
func SortedKeys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
