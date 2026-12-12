// Package code builds the level-1 symbol index: definitions with line ranges
// and content hashes. Go is parsed exactly; other languages use light
// extractors and report confidence "probable".
package code

import (
	"crypto/sha256"
	"encoding/hex"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
)

// Symbol is one definition.
type Symbol struct {
	Path  string
	QName string
	Kind  string
	Sig   string
	Start int // 1-based line
	End   int
	Hash  string
	Lang  string
	Conf  string // exact | probable
}

// LangOf maps a file extension to a language id ("" = unsupported).
func LangOf(path string) string {
	i := strings.LastIndex(path, ".")
	if i < 0 {
		return ""
	}
	switch strings.ToLower(path[i:]) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".rs":
		return "rust"
	case ".gd":
		return "gdscript"
	}
	return ""
}

// HashText hashes a code span, ignoring trailing whitespace and CRLF.
func HashText(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	sum := sha256.Sum256([]byte(strings.TrimRight(strings.Join(lines, "\n"), "\n")))
	return hex.EncodeToString(sum[:])[:12]
}

// Extract returns the symbols of one file.
func Extract(path string, src []byte) ([]Symbol, error) {
	lang := LangOf(path)
	var syms []Symbol
	var err error
	switch lang {
	case "go":
		syms, err = extractGo(path, src)
	case "python":
		syms = extractIndent(path, string(src), "python", pyRe)
	case "gdscript":
		syms = extractIndent(path, string(src), "gdscript", gdRe)
	case "typescript", "javascript":
		syms = extractBrace(path, string(src), lang, tsPatterns)
	case "rust":
		syms = extractBrace(path, string(src), lang, rsPatterns)
	}
	return syms, err
}

func extractGo(path string, src []byte) ([]Symbol, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil && f == nil {
		return nil, err
	}
	var out []Symbol
	text := string(src)
	add := func(name, kind string, pos, end token.Pos, sigEnd token.Pos) {
		po, eo := fset.Position(pos).Offset, fset.Position(end).Offset
		so := eo
		if sigEnd.IsValid() {
			so = fset.Position(sigEnd).Offset
		}
		if po < 0 || eo > len(text) || po > eo || so > len(text) {
			return
		}
		sig := strings.Join(strings.Fields(text[po:so]), " ")
		if len(sig) > 200 {
			sig = sig[:200]
		}
		out = append(out, Symbol{Path: path, QName: name, Kind: kind, Sig: sig, Start: fset.Position(pos).Line,
			End: fset.Position(end).Line, Hash: HashText(text[po:eo]), Lang: "go", Conf: "exact"})
	}
	for _, d := range f.Decls {
		switch dd := d.(type) {
		case *ast.FuncDecl:
			name, kind := dd.Name.Name, "func"
			if dd.Recv != nil && len(dd.Recv.List) > 0 {
				name, kind = recvName(dd.Recv.List[0].Type)+"."+name, "method"
			}
			sigEnd := token.NoPos
			if dd.Body != nil {
				sigEnd = dd.Body.Lbrace
			}
			add(name, kind, dd.Pos(), dd.End(), sigEnd)
		case *ast.GenDecl:
			for _, sp := range dd.Specs {
				switch s := sp.(type) {
				case *ast.TypeSpec:
					kind := "type"
					switch s.Type.(type) {
					case *ast.StructType:
						kind = "struct"
					case *ast.InterfaceType:
						kind = "interface"
					}
					add(s.Name.Name, kind, s.Pos(), s.End(), token.NoPos)
				case *ast.ValueSpec:
					k := "var"
					if dd.Tok == token.CONST {
						k = "const"
					}
					for _, n := range s.Names {
						add(n.Name, k, s.Pos(), s.End(), token.NoPos)
					}
				}
			}
		}
	}
	return out, nil
}

func recvName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return recvName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvName(t.X)
	case *ast.IndexListExpr:
		return recvName(t.X)
	}
	return "?"
}

var (
	pyRe = regexp.MustCompile(`^(\s*)(?:async\s+def|def|class)\s+([A-Za-z_]\w*)`)
	gdRe = regexp.MustCompile(`^(\s*)(?:static\s+)?(?:func|class)\s+([A-Za-z_]\w*)`)
)

func indentOf(line string) int {
	n := 0
	for _, c := range line {
		switch c {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

type frame struct {
	indent int
	name   string
	class  bool
}

func extractIndent(path, src, lang string, re *regexp.Regexp) []Symbol {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var out []Symbol
	var stack []frame
	for i := 0; i < len(lines); i++ {
		m := re.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		ind := indentOf(lines[i])
		for len(stack) > 0 && stack[len(stack)-1].indent >= ind {
			stack = stack[:len(stack)-1]
		}
		trim := strings.TrimSpace(lines[i])
		isClass := strings.HasPrefix(trim, "class ")
		// Signature may span lines until parens balance and the line ends with ':' (python).
		sigEnd := i
		depth := strings.Count(lines[i], "(") - strings.Count(lines[i], ")")
		for depth > 0 && sigEnd+1 < len(lines) && sigEnd-i < 15 {
			sigEnd++
			depth += strings.Count(lines[sigEnd], "(") - strings.Count(lines[sigEnd], ")")
		}
		end := sigEnd
		for j := sigEnd + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "" {
				continue
			}
			if indentOf(lines[j]) <= ind {
				break
			}
			end = j
		}
		qn := m[2]
		kind := "func"
		if isClass {
			kind = "class"
		}
		if len(stack) > 0 {
			qn = stack[len(stack)-1].name + "." + qn
			if stack[len(stack)-1].class && !isClass {
				kind = "method"
			}
		}
		sig := strings.Join(strings.Fields(strings.Join(lines[i:sigEnd+1], " ")), " ")
		if len(sig) > 200 {
			sig = sig[:200]
		}
		out = append(out, Symbol{Path: path, QName: qn, Kind: kind, Sig: sig, Start: i + 1, End: end + 1,
			Hash: HashText(strings.Join(lines[i:end+1], "\n")), Lang: lang, Conf: "probable"})
		stack = append(stack, frame{indent: ind, name: qn, class: isClass})
	}
	return out
}

type pat struct {
	re    *regexp.Regexp
	kind  string
	name  int
	class bool // opens a class-like scope for method detection
}

var tsPatterns = []pat{
	{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\*?\s+([A-Za-z_$][\w$]*)`), "func", 1, false},
	{regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:abstract\s+)?class\s+([A-Za-z_$][\w$]*)`), "class", 1, true},
	{regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*(?::[^=]+)?=>`), "func", 1, false},
	{regexp.MustCompile(`^\s*(?:export\s+)?interface\s+([A-Za-z_$][\w$]*)`), "interface", 1, false},
	{regexp.MustCompile(`^\s*(?:export\s+)?type\s+([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*=`), "type", 1, false},
}

var tsMethodRe = regexp.MustCompile(`^\s+(?:(?:public|private|protected|static|async|override|readonly)\s+)*([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\([^)]*\)\s*(?::[^{;]+)?\{`)

var tsKeywords = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "function": true, "return": true, "constructor": false}

var rsPatterns = []pat{
	{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:const\s+)?fn\s+([A-Za-z_]\w*)`), "func", 1, false},
	{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?struct\s+([A-Za-z_]\w*)`), "struct", 1, false},
	{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?enum\s+([A-Za-z_]\w*)`), "enum", 1, false},
	{regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?trait\s+([A-Za-z_]\w*)`), "trait", 1, false},
	{regexp.MustCompile(`^\s*impl(?:<[^>]*>)?\s+(?:[A-Za-z_][\w:<>, ]*\s+for\s+)?([A-Za-z_]\w*)`), "impl", 1, true},
}

func extractBrace(path, src, lang string, pats []pat) []Symbol {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	ends := braceEnds(lines)
	// Signature may put `{` on a later line: borrow the block end of the next
	// line that opens one, within 4 lines, unless a `;` ends the statement first.
	for i, line := range lines {
		if ends[i] != i || strings.Contains(line, "{") || strings.Contains(line, ";") || strings.Contains(line, "=>") {
			continue
		}
		for j := i + 1; j < len(lines) && j <= i+4; j++ {
			if strings.Contains(lines[j], ";") {
				break
			}
			if strings.Contains(lines[j], "{") {
				ends[i] = ends[j]
				break
			}
		}
	}
	var out []Symbol
	classEnd := 0
	className := ""
	for i, line := range lines {
		if classEnd > 0 && i+1 > classEnd {
			classEnd, className = 0, ""
		}
		matched := false
		for _, p := range pats {
			m := p.re.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			matched = true
			name := m[p.name]
			kind := p.kind
			qn := name
			if classEnd > 0 && (p.kind == "func") && lang == "rust" {
				qn, kind = className+"."+name, "method"
			}
			end := ends[i]
			if end < i {
				end = i
			}
			out = append(out, mk(path, qn, kind, lines, i, end, lang))
			if p.class {
				classEnd, className = end+1, name
			}
			break
		}
		if matched || lang == "rust" || classEnd == 0 {
			continue
		}
		if m := tsMethodRe.FindStringSubmatch(line); m != nil && !tsKeywords[m[1]] {
			end := ends[i]
			if end < i {
				end = i
			}
			out = append(out, mk(path, className+"."+m[1], "method", lines, i, end, lang))
		}
	}
	return out
}

func mk(path, qn, kind string, lines []string, i, end int, lang string) Symbol {
	sig := strings.TrimSpace(lines[i])
	if k := strings.Index(sig, "{"); k > 0 {
		sig = strings.TrimSpace(sig[:k])
	}
	if len(sig) > 200 {
		sig = sig[:200]
	}
	return Symbol{Path: path, QName: qn, Kind: kind, Sig: sig, Start: i + 1, End: end + 1,
		Hash: HashText(strings.Join(lines[i:end+1], "\n")), Lang: lang, Conf: "probable"}
}

// braceEnds returns, for each line index that opens a brace block, the index
// of the line where it closes (or the same line when no block opens).
func braceEnds(lines []string) []int {
	ends := make([]int, len(lines))
	for i := range ends {
		ends[i] = i
	}
	type open struct{ line int }
	var stack []open
	inBlock := false
	for i, line := range lines {
		inStr := byte(0)
		for j := 0; j < len(line); j++ {
			c := line[j]
			switch {
			case inBlock:
				if c == '*' && j+1 < len(line) && line[j+1] == '/' {
					inBlock = false
					j++
				}
			case inStr != 0:
				if c == '\\' {
					j++
				} else if c == inStr {
					inStr = 0
				}
			case c == '/' && j+1 < len(line) && line[j+1] == '/':
				j = len(line)
			case c == '/' && j+1 < len(line) && line[j+1] == '*':
				inBlock = true
				j++
			case c == '"' || c == '\'' || c == '`':
				inStr = c
			case c == '{':
				stack = append(stack, open{i})
			case c == '}':
				if len(stack) > 0 {
					o := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					if ends[o.line] < i {
						ends[o.line] = i
					}
				}
			}
		}
	}
	return ends
}
