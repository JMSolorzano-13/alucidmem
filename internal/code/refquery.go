package code

import (
	"database/sql"
	"fmt"
	"strings"
)

// RefResult is the answer to a refs or callers query.
type RefResult struct {
	Name      string // bare name searched
	Refs      []Ref  // at most the limit, ordered by path then line
	Total     int    // matches before the limit
	Files     int    // distinct files among all matches
	Ambiguity int    // definitions in the symbol index that share this bare name
	Defs      []Symbol
}

// Refs lists occurrences of a name. name may be qualified (Type.method,
// pkg::fn): only its last segment is matched, and Ambiguity tells how many
// indexed definitions share it. callsOnly keeps kind=call.
func Refs(db *sql.DB, name string, callsOnly bool, limit int) (*RefResult, error) {
	bare := lastSegment(strings.TrimSpace(name))
	if bare == "" {
		return nil, fmt.Errorf("code: empty name")
	}
	if limit <= 0 {
		limit = 100
	}
	res := &RefResult{Name: bare}
	cond, args := `name=?`, []any{bare}
	if callsOnly {
		cond += ` AND kind='call'`
	}
	if err := db.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT path) FROM refs WHERE `+cond, args...).Scan(&res.Total, &res.Files); err != nil {
		return nil, fmt.Errorf("code: count refs: %w", err)
	}
	rows, err := db.Query(`SELECT path,line,name,enclosing,kind FROM refs WHERE `+cond+` ORDER BY path,line LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("code: query refs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.Path, &r.Line, &r.Name, &r.Enclosing, &r.Kind); err != nil {
			return nil, fmt.Errorf("code: scan refs: %w", err)
		}
		res.Refs = append(res.Refs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// GLOB, not LIKE: name matching is case-sensitive.
	esc := strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]").Replace(bare)
	defs, err := query(db, `SELECT path,qname,kind,sig,start,end,hash,lang,conf FROM symbols
	  WHERE qname=? OR qname GLOB ? OR qname GLOB ? ORDER BY path,start`, bare, "*."+esc, "*::"+esc)
	if err != nil {
		return nil, err
	}
	res.Ambiguity = len(defs)
	if len(defs) > 5 {
		defs = defs[:5]
	}
	res.Defs = defs
	return res, nil
}
