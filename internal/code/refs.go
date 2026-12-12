package code

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"unicode/utf8"
)

// Ref is one occurrence of an identifier at a non-definition position.
// Kind is "call" (identifier directly followed by "(", or a Go call target)
// or "ref" (any other occurrence). Matching is by name, never by type.
type Ref struct {
	Path      string
	Line      int
	Name      string
	Enclosing string // qualified symbol containing the line ("" = file level)
	Kind      string // call | ref
}

// RefConfidence is the confidence label of the refs extractor per language.
func RefConfidence(lang string) string {
	if lang == "go" {
		return "exact"
	}
	return "probable"
}

// noiseRef lists names too common to be useful as plain references. Calls are
// never filtered.
var noiseRef = map[string]bool{
	"self": true, "cls": true, "this": true, "true": true, "false": true, "nil": true, "None": true,
	"True": true, "False": true, "null": true, "undefined": true, "_": true, "iota": true,
}

// KeepRef reports whether a plain reference with this name is stored.
func KeepRef(name string) bool { return len(name) >= 2 && !noiseRef[name] }

// ExtractRefs returns the references of one file. syms are the file's symbols
// (from Extract) and give the enclosing symbol and the definition positions
// that must not count as references.
func ExtractRefs(path string, src []byte, syms []Symbol) ([]Ref, error) {
	lang := LangOf(path)
	var raw []Ref
	switch lang {
	case "go":
		var err error
		raw, err = goRefs(path, src)
		if err != nil {
			return nil, err
		}
	case "":
		return nil, nil
	default:
		raw = lexRefs(path, lang, src, syms)
	}
	encl := enclosingByLine(syms)
	seen := map[[3]string]bool{}
	var out []Ref
	for _, r := range raw {
		if r.Kind == "ref" && !KeepRef(r.Name) {
			continue
		}
		k := [3]string{fmt.Sprint(r.Line), r.Name, r.Kind}
		if seen[k] {
			continue
		}
		seen[k] = true
		if r.Line >= 0 && r.Line < len(encl) {
			r.Enclosing = encl[r.Line]
		}
		r.Path = path
		out = append(out, r)
	}
	return out, nil
}

// lexRefs is the lexical path: identifier scan plus definition-line filtering.
func lexRefs(path, lang string, src []byte, syms []Symbol) []Ref {
	defs := map[int]map[string]bool{}
	for _, s := range syms {
		m := defs[s.Start]
		if m == nil {
			m = map[string]bool{}
			defs[s.Start] = m
		}
		m[lastSegment(s.QName)] = true
	}
	var raw []Ref
	for _, o := range ScanLexical(lang, string(src)) {
		if m := defs[o.Line]; m != nil && m[o.Name] {
			delete(m, o.Name) // first occurrence on a definition line is the definition itself
			continue
		}
		kind := "ref"
		if o.Call {
			kind = "call"
		}
		raw = append(raw, Ref{Path: path, Line: o.Line, Name: o.Name, Kind: kind})
	}
	return raw
}

func lastSegment(qn string) string {
	if i := strings.LastIndexAny(qn, ".:"); i >= 0 {
		return qn[i+1:]
	}
	return qn
}

// LastSegment returns the bare name of a qualified name (a.b -> b, a::b -> b).
func LastSegment(qn string) string { return lastSegment(qn) }

// enclosingByLine maps each line to its innermost symbol: larger spans are
// painted first so nested symbols overwrite them.
func enclosingByLine(syms []Symbol) []string {
	maxLine := 0
	for _, s := range syms {
		if s.End > maxLine {
			maxLine = s.End
		}
	}
	out := make([]string, maxLine+2)
	order := make([]Symbol, len(syms))
	copy(order, syms)
	sort.SliceStable(order, func(i, j int) bool {
		return order[i].End-order[i].Start > order[j].End-order[j].Start
	})
	for _, s := range order {
		for l := s.Start; l <= s.End && l < len(out); l++ {
			if l >= 0 {
				out[l] = s.QName
			}
		}
	}
	return out
}

// goRefs walks the Go AST. Definition names (package, func, type, import
// aliases, labels) are skipped; every other identifier is a reference, and a
// call target is a call. No type resolution: same-named symbols are not told
// apart.
func goRefs(path string, src []byte) ([]Ref, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil && f == nil {
		return nil, err
	}
	skip := map[*ast.Ident]bool{f.Name: true}
	calls := map[*ast.Ident]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			skip[x.Name] = true
		case *ast.TypeSpec:
			skip[x.Name] = true
		case *ast.ImportSpec:
			if x.Name != nil {
				skip[x.Name] = true
			}
		case *ast.LabeledStmt:
			skip[x.Label] = true
		case *ast.BranchStmt:
			if x.Label != nil {
				skip[x.Label] = true
			}
		case *ast.CallExpr:
			if id := callTarget(x.Fun); id != nil {
				calls[id] = true
			}
		}
		return true
	})
	var out []Ref
	ast.Inspect(f, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || skip[id] {
			return true
		}
		kind := "ref"
		if calls[id] {
			kind = "call"
		}
		out = append(out, Ref{Line: fset.Position(id.Pos()).Line, Name: id.Name, Kind: kind})
		return true
	})
	return out, nil
}

func callTarget(e ast.Expr) *ast.Ident {
	switch t := e.(type) {
	case *ast.Ident:
		return t
	case *ast.SelectorExpr:
		return t.Sel
	case *ast.ParenExpr:
		return callTarget(t.X)
	case *ast.IndexExpr:
		return callTarget(t.X)
	case *ast.IndexListExpr:
		return callTarget(t.X)
	}
	return nil
}

// Occ is one identifier occurrence found by the lexical scanner.
type Occ struct {
	Line int
	Name string
	Call bool
}

type lexCfg struct {
	lineComment string
	block       bool
	nested      bool // nested block comments (Rust)
	multiline   bool // plain "..." strings may span lines (Rust)
	triple      bool // """ and ''' strings (Python, GDScript)
	template    bool // backtick templates with ${...} (JS, TS)
	rawBacktick bool // Go raw strings
	fstrings    bool // Python f-strings
	rust        bool
	regex       bool
	dollar      bool // $ is an identifier character
	hardKW      bool // keywords stay keywords after "." (Python "from . import x")
	keywords    map[string]bool
	declKW      map[string]bool
}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var lexCfgs = map[string]*lexCfg{
	"python": {lineComment: "#", triple: true, fstrings: true, hardKW: true,
		keywords: words("False None True and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield"),
		declKW:   words("def class")},
	"gdscript": {lineComment: "#", triple: true,
		keywords: words("and as assert await break breakpoint class class_name const continue elif else enum extends for func if in is match not null or pass preload return self signal static super true false var void while yield"),
		declKW:   words("func class class_name signal enum")},
	"javascript": {lineComment: "//", block: true, template: true, regex: true, dollar: true,
		keywords: words("break case catch class const continue debugger default delete do else export extends false finally for function if import in instanceof let new null return super switch this throw true try typeof var void while with yield await async"),
		declKW:   words("function class interface type enum namespace")},
	"rust": {lineComment: "//", block: true, nested: true, multiline: true, rust: true,
		keywords: words("as async await break const continue crate dyn else enum extern false fn for if impl in let loop match mod move mut pub ref return self Self static struct super trait true type unsafe use where while"),
		declKW:   words("fn struct enum trait type mod")},
	"go": {lineComment: "//", block: true, rawBacktick: true,
		keywords: words("break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var"),
		declKW:   words("func type")},
}

func init() { lexCfgs["typescript"] = lexCfgs["javascript"] }

// ScanLexical finds identifier occurrences in source text, skipping comments
// and string literals (best effort, no real parser). An identifier directly
// followed by "(" is a call. Keywords and the name right after a declaration
// keyword are skipped.
func ScanLexical(lang, src string) []Occ {
	cfg := lexCfgs[lang]
	if cfg == nil {
		return nil
	}
	sc := &scanner{cfg: cfg, s: strings.ReplaceAll(src, "\r\n", "\n"), line: 1}
	sc.run(false)
	return sc.out
}

type scanner struct {
	cfg  *lexCfg
	s    string
	i    int
	line int
	out  []Occ
	last string // previous significant token: an identifier, or one punctuation byte
}

func isIdentStart(c byte, dollar bool) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 || dollar && c == '$'
}

func isIdentChar(c byte, dollar bool) bool {
	return isIdentStart(c, dollar) || c >= '0' && c <= '9'
}

// run scans code. With endOnBrace it returns after the "}" that closes the
// expression of a template or f-string.
func (sc *scanner) run(endOnBrace bool) {
	cfg, s := sc.cfg, sc.s
	depth := 0
	for sc.i < len(s) {
		c := s[sc.i]
		switch {
		case c == '\n':
			sc.line++
			sc.i++
		case c == ' ' || c == '\t' || c == '\r':
			sc.i++
		case cfg.lineComment != "" && strings.HasPrefix(s[sc.i:], cfg.lineComment):
			for sc.i < len(s) && s[sc.i] != '\n' {
				sc.i++
			}
		case cfg.block && strings.HasPrefix(s[sc.i:], "/*"):
			sc.skipBlock()
		case c == '"' || c == '\'' && !cfg.rust || c == '`' && (cfg.template || cfg.rawBacktick):
			sc.str(c, false)
			sc.last = "\""
		case c == '\'' && cfg.rust:
			sc.rustQuote()
			sc.last = "\""
		case c == '/' && cfg.regex && sc.regexAllowed():
			sc.skipRegex()
			sc.last = "\""
		case c >= '0' && c <= '9':
			sc.number()
			sc.last = "0"
		case isIdentStart(c, cfg.dollar):
			sc.ident()
		case c == '{':
			depth++
			sc.i++
			sc.last = "{"
		case c == '}':
			if endOnBrace && depth == 0 {
				sc.i++
				return
			}
			depth--
			sc.i++
			sc.last = "}"
		default:
			sc.last = string(c)
			sc.i++
		}
	}
}

func (sc *scanner) number() {
	s := sc.s
	for sc.i < len(s) {
		c := s[sc.i]
		if isIdentChar(c, false) || c == '.' && sc.i+1 < len(s) && s[sc.i+1] >= '0' && s[sc.i+1] <= '9' {
			sc.i++
			continue
		}
		break
	}
}

func (sc *scanner) skipBlock() {
	s := sc.s
	sc.i += 2
	level := 1
	for sc.i < len(s) && level > 0 {
		switch {
		case s[sc.i] == '\n':
			sc.line++
			sc.i++
		case strings.HasPrefix(s[sc.i:], "*/"):
			level--
			sc.i += 2
		case sc.cfg.nested && strings.HasPrefix(s[sc.i:], "/*"):
			level++
			sc.i += 2
		default:
			sc.i++
		}
	}
}

// regexAllowed guesses whether "/" starts a regex literal (JS/TS): true after
// an operator or keyword, false after an operand.
func (sc *scanner) regexAllowed() bool {
	switch sc.last {
	case "", "(", ",", "=", ":", "[", "!", "&", "|", "?", "{", "}", ";", "+", "-", "*", "%", "<", ">", "~", "^":
		return true
	case "return", "typeof", "case", "in", "of", "delete", "void", "throw", "new", "yield", "await":
		return true
	}
	return false
}

func (sc *scanner) skipRegex() {
	s := sc.s
	sc.i++
	inClass := false
	for sc.i < len(s) && s[sc.i] != '\n' {
		c := s[sc.i]
		switch {
		case c == '\\':
			sc.i++
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			sc.i++
			for sc.i < len(s) && isIdentChar(s[sc.i], false) {
				sc.i++
			}
			return
		}
		sc.i++
	}
}

// rustQuote handles ' in Rust: a char literal is skipped, a lifetime's name is skipped.
func (sc *scanner) rustQuote() {
	s := sc.s
	if sc.i+1 >= len(s) {
		sc.i++
		return
	}
	if s[sc.i+1] == '\\' {
		sc.i += 2
		for sc.i < len(s) && s[sc.i] != '\'' && s[sc.i] != '\n' {
			sc.i++
		}
		if sc.i < len(s) && s[sc.i] == '\'' {
			sc.i++
		}
		return
	}
	_, size := utf8.DecodeRuneInString(s[sc.i+1:])
	if sc.i+1+size < len(s) && s[sc.i+1+size] == '\'' {
		sc.i += size + 2
		return
	}
	sc.i++ // lifetime: drop the quote and its name
	for sc.i < len(s) && isIdentChar(s[sc.i], false) {
		sc.i++
	}
}

// str skips a string literal starting at sc.i. fstring makes {expr} parts scan as code.
func (sc *scanner) str(q byte, fstring bool) {
	cfg, s := sc.cfg, sc.s
	triple := false
	if cfg.triple && q != '`' && strings.HasPrefix(s[sc.i:], strings.Repeat(string(q), 3)) {
		triple = true
		sc.i += 3
	} else {
		sc.i++
	}
	multi := triple || q == '`' || cfg.multiline
	for sc.i < len(s) {
		c := s[sc.i]
		switch {
		case c == '\n':
			if !multi {
				return // unterminated: do not swallow the rest of the file
			}
			sc.line++
			sc.i++
		case c == '\\' && !(q == '`' && cfg.rawBacktick):
			if sc.i+1 < len(s) && s[sc.i+1] == '\n' {
				sc.line++
			}
			sc.i += 2
		case triple && strings.HasPrefix(s[sc.i:], strings.Repeat(string(q), 3)):
			sc.i += 3
			return
		case !triple && c == q:
			sc.i++
			return
		case q == '`' && cfg.template && c == '$' && sc.i+1 < len(s) && s[sc.i+1] == '{':
			sc.i += 2
			saved := sc.last
			sc.run(true)
			sc.last = saved
		case fstring && c == '{':
			if sc.i+1 < len(s) && s[sc.i+1] == '{' {
				sc.i += 2
				continue
			}
			sc.i++
			saved := sc.last
			sc.run(true)
			sc.last = saved
		default:
			sc.i++
		}
	}
}

func (sc *scanner) ident() {
	cfg, s := sc.cfg, sc.s
	start := sc.i
	for sc.i < len(s) && isIdentChar(s[sc.i], cfg.dollar) {
		sc.i++
	}
	name := s[start:sc.i]
	// String prefixes: f"..", rb'..', r#".."# do not count as identifiers.
	if sc.i < len(s) {
		n := s[sc.i]
		if (n == '"' || n == '\'' && !cfg.rust) && len(name) <= 2 && cfg.triple && strings.Trim(name, "rRbBfFuU") == "" {
			sc.str(n, cfg.fstrings && strings.ContainsAny(name, "fF"))
			sc.last = "\""
			return
		}
		if cfg.rust && (name == "r" || name == "br") && (n == '"' || n == '#') {
			sc.rustRaw()
			sc.last = "\""
			return
		}
	}
	prev := sc.last
	sc.last = name
	if prev == "." && !(start >= 2 && s[start-2:start] == "..") && !(cfg.hardKW && cfg.keywords[name]) {
		sc.emit(name)
		return
	}
	if cfg.keywords[name] {
		return
	}
	if cfg.declKW[prev] {
		return
	}
	if prev == "$" || prev == "%" && cfg.lineComment == "#" && cfg.triple && sc.gdNodePath(start) {
		return // GDScript $Node and %Node paths
	}
	sc.emit(name)
}

func (sc *scanner) gdNodePath(start int) bool {
	return start > 0 && sc.s[start-1] == '%' && (start == 1 || !isIdentChar(sc.s[start-2], false))
}

func (sc *scanner) emit(name string) {
	s := sc.s
	call := sc.i < len(s) && s[sc.i] == '('
	if sc.cfg.rust && sc.i+1 < len(s) && s[sc.i] == '!' && (s[sc.i+1] == '(' || s[sc.i+1] == '[' || s[sc.i+1] == '{') {
		call = true
	}
	sc.out = append(sc.out, Occ{Line: sc.line, Name: name, Call: call})
}

// rustRaw skips r"..." and r#"..."# (sc.i is at the first " or #).
func (sc *scanner) rustRaw() {
	s := sc.s
	hashes := 0
	for sc.i < len(s) && s[sc.i] == '#' {
		hashes++
		sc.i++
	}
	if sc.i >= len(s) || s[sc.i] != '"' {
		return
	}
	sc.i++
	closer := "\"" + strings.Repeat("#", hashes)
	for sc.i < len(s) && !strings.HasPrefix(s[sc.i:], closer) {
		if s[sc.i] == '\n' {
			sc.line++
		}
		sc.i++
	}
	if sc.i < len(s) {
		sc.i += len(closer)
	}
}
