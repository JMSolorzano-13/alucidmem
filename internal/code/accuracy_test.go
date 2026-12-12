package code

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type occKey struct {
	Path string
	Line int
	Name string
}

type score struct {
	TP, Truth, Got int
}

func (s score) precision() float64 {
	if s.Got == 0 {
		return 1
	}
	return float64(s.TP) / float64(s.Got)
}

func (s score) recall() float64 {
	if s.Truth == 0 {
		return 1
	}
	return float64(s.TP) / float64(s.Truth)
}

func compare(truth, got map[occKey]bool) score {
	s := score{Truth: len(truth), Got: len(got)}
	for k := range got {
		if truth[k] {
			s.TP++
		}
	}
	return s
}

// splitRefs turns refs into the two comparison sets: calls, and every
// occurrence (what `code refs` returns). Plain refs pass the storage filter.
func splitRefs(refs []Ref) (calls, all map[occKey]bool) {
	calls, all = map[occKey]bool{}, map[occKey]bool{}
	for _, r := range refs {
		k := occKey{r.Path, r.Line, r.Name}
		all[k] = true
		if r.Kind == "call" {
			calls[k] = true
		}
	}
	return
}

// goTruth is an independent go/ast pass: call targets and every identifier
// except definition names (package, func, type, import alias, labels).
func goTruth(t *testing.T, root string) (calls, all map[occKey]bool, files map[string][]byte) {
	t.Helper()
	calls, all, files = map[occKey]bool{}, map[occKey]bool{}, map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		files[rel] = src
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		defs := map[*ast.Ident]bool{f.Name: true}
		callee := map[*ast.Ident]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				defs[x.Name] = true
			case *ast.TypeSpec:
				defs[x.Name] = true
			case *ast.ImportSpec:
				if x.Name != nil {
					defs[x.Name] = true
				}
			case *ast.LabeledStmt:
				defs[x.Label] = true
			case *ast.BranchStmt:
				if x.Label != nil {
					defs[x.Label] = true
				}
			case *ast.CallExpr:
				fun := x.Fun
				for {
					if pe, ok := fun.(*ast.ParenExpr); ok {
						fun = pe.X
						continue
					}
					if ie, ok := fun.(*ast.IndexExpr); ok {
						fun = ie.X
						continue
					}
					if il, ok := fun.(*ast.IndexListExpr); ok {
						fun = il.X
						continue
					}
					break
				}
				switch c := fun.(type) {
				case *ast.Ident:
					callee[c] = true
				case *ast.SelectorExpr:
					callee[c.Sel] = true
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || defs[id] {
				return true
			}
			k := occKey{rel, fset.Position(id.Pos()).Line, id.Name}
			if callee[id] {
				calls[k] = true
				all[k] = true
			} else if KeepRef(id.Name) {
				all[k] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return
}

func report(t *testing.T, label string, calls, refs score) {
	t.Helper()
	t.Logf("ACCURACY %s: calls precision=%.2f%% recall=%.2f%% (truth=%d got=%d) | refs precision=%.2f%% recall=%.2f%% (truth=%d got=%d)",
		label, 100*calls.precision(), 100*calls.recall(), calls.Truth, calls.Got,
		100*refs.precision(), 100*refs.recall(), refs.Truth, refs.Got)
}

// Go exact path through the real index and SQL, against an independent
// go/ast pass over this repository. Also checks the enclosing symbol of calls.
func TestAccuracyGoExactOnThisRepo(t *testing.T) {
	root, _ := filepath.Abs("../..")
	tc, ta, files := goTruth(t, root)
	db := newTestDB(t)
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT path,line,name,kind,enclosing FROM refs WHERE path LIKE '%.go'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []Ref
	for rows.Next() {
		var r Ref
		if err := rows.Scan(&r.Path, &r.Line, &r.Name, &r.Kind, &r.Enclosing); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	gc, ga := splitRefs(got)
	cs, rs := compare(tc, gc), compare(ta, ga)
	report(t, "go exact (go/ast on this repo, same parser: consistency check)", cs, rs)
	if cs.precision() < 0.999 || cs.recall() < 0.999 || rs.precision() < 0.999 || rs.recall() < 0.999 {
		t.Fatalf("exact Go path must match go/ast: calls %+v refs %+v", cs, rs)
	}

	// Enclosing: compare with the FuncDecl that contains each call line.
	type span struct {
		name       string
		start, end int
	}
	spans := map[string][]span{}
	for rel, src := range files {
		fset := token.NewFileSet()
		f, _ := parser.ParseFile(fset, rel, src, 0)
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				name := fd.Name.Name
				if fd.Recv != nil && len(fd.Recv.List) > 0 {
					name = recvName(fd.Recv.List[0].Type) + "." + name
				}
				spans[rel] = append(spans[rel], span{name, fset.Position(fd.Pos()).Line, fset.Position(fd.End()).Line})
			}
		}
	}
	checked, ok := 0, 0
	for _, r := range got {
		if r.Kind != "call" {
			continue
		}
		for _, sp := range spans[r.Path] {
			if r.Line >= sp.start && r.Line <= sp.end {
				checked++
				if r.Enclosing == sp.name {
					ok++
				}
			}
		}
	}
	t.Logf("ACCURACY go enclosing symbol of calls inside funcs: %d/%d correct (%.1f%%)", ok, checked, 100*float64(ok)/float64(checked))
	if checked == 0 || float64(ok)/float64(checked) < 0.999 {
		t.Fatalf("enclosing wrong: %d/%d", ok, checked)
	}
}

// The lexical scanner (used for every non-Go language) run on Go source and
// scored against go/ast: a real-code proxy for the brace-language scanners.
func TestAccuracyLexicalOnGoSource(t *testing.T) {
	root, _ := filepath.Abs("../..")
	tc, ta, files := goTruth(t, root)
	var refs []Ref
	for rel, src := range files {
		syms, _ := Extract(rel, src)
		for _, r := range lexRefs(rel, "go", src, syms) {
			if r.Kind == "ref" && !KeepRef(r.Name) {
				continue
			}
			refs = append(refs, r)
		}
	}
	gc, ga := splitRefs(refs)
	cs, rs := compare(tc, gc), compare(ta, ga)
	report(t, "lexical scanner on Go source vs go/ast (proxy for ts/js/rust)", cs, rs)
	if cs.precision() < 0.95 || cs.recall() < 0.95 || rs.precision() < 0.90 || rs.recall() < 0.90 {
		t.Fatalf("lexical scanner degraded: calls %+v refs %+v", cs, rs)
	}
}

const pyTruthScript = `
import ast, sys, json
out = {}
def add(path, line, name, kind):
    k = (path, line, name)
    if kind == "call" or k not in out:
        out[k] = kind
for path in sys.argv[1:]:
    try:
        tree = ast.parse(open(path, encoding="utf-8").read())
    except Exception:
        continue
    for n in ast.walk(tree):
        if isinstance(n, ast.Name):
            add(path, n.lineno, n.id, "ref")
        elif isinstance(n, ast.Attribute):
            add(path, n.end_lineno, n.attr, "ref")
        elif isinstance(n, ast.arg):
            add(path, n.lineno, n.arg, "ref")
        elif isinstance(n, ast.keyword) and n.arg:
            add(path, n.lineno, n.arg, "ref")
        elif isinstance(n, (ast.Global, ast.Nonlocal)):
            for nm in n.names:
                add(path, n.lineno, nm, "ref")
        elif isinstance(n, ast.ImportFrom) and n.module:
            for part in n.module.split("."):
                add(path, n.lineno, part, "ref")
        elif isinstance(n, ast.alias):
            for part in n.name.split("."):
                add(path, n.lineno, part, "ref")
            if n.asname:
                add(path, n.lineno, n.asname, "ref")
        elif isinstance(n, ast.ExceptHandler) and n.name:
            add(path, n.lineno, n.name, "ref")
    for n in ast.walk(tree):
        if isinstance(n, ast.Call):
            f = n.func
            if isinstance(f, ast.Name):
                add(path, f.lineno, f.id, "call")
            elif isinstance(f, ast.Attribute):
                add(path, f.end_lineno, f.attr, "call")
json.dump([[p, l, nm, k] for (p, l, nm), k in out.items()], sys.stdout)
`

// pyAccuracy scores the lexical scanner against Python's own ast.
func pyAccuracy(t *testing.T, root string, rels []string) (score, score) {
	t.Helper()
	args := append([]string{"-c", pyTruthScript}, func() []string {
		abs := make([]string, len(rels))
		for i, r := range rels {
			abs[i] = filepath.Join(root, r)
		}
		return abs
	}()...)
	var out, errb bytes.Buffer
	cmd := exec.Command("python3", args...)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("python3 truth: %v: %s", err, errb.String())
	}
	var rows [][]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("truth json: %v", err)
	}
	tc, ta := map[occKey]bool{}, map[occKey]bool{}
	parsed := map[string]bool{}
	for _, r := range rows {
		abs, _ := r[0].(string)
		rel, _ := filepath.Rel(root, abs)
		rel = filepath.ToSlash(rel)
		parsed[rel] = true
		line, name, kind := int(r[1].(float64)), r[2].(string), r[3].(string)
		k := occKey{rel, line, name}
		if kind == "call" {
			tc[k], ta[k] = true, true
		} else if KeepRef(name) {
			ta[k] = true
		}
	}
	var refs []Ref
	for _, rel := range rels {
		src, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if !hasTruth(rows, filepath.Join(root, rel)) {
			continue // file that Python's ast could not parse is not scored
		}
		syms, _ := Extract(rel, src)
		got, _ := ExtractRefs(rel, src, syms)
		refs = append(refs, got...)
	}
	gc, ga := splitRefs(refs)
	return compare(tc, gc), compare(ta, ga)
}

func hasTruth(rows [][]any, abs string) bool {
	for _, r := range rows {
		if r[0].(string) == abs {
			return true
		}
	}
	return false
}

func TestAccuracyPythonFixture(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	root, _ := filepath.Abs("testdata")
	cs, rs := pyAccuracy(t, root, []string{"fixture.py"})
	report(t, "python fixture vs ast", cs, rs)
	if cs.precision() < 0.95 || cs.recall() < 0.95 || rs.precision() < 0.90 || rs.recall() < 0.90 {
		t.Fatalf("python scanner degraded: calls %+v refs %+v", cs, rs)
	}
}

// Optional: ALUCIDMEM_TEST_PYDIR=/path/to/python/project scores every .py file there.
func TestAccuracyPythonCorpus(t *testing.T) {
	dir := os.Getenv("ALUCIDMEM_TEST_PYDIR")
	if dir == "" {
		t.Skip("set ALUCIDMEM_TEST_PYDIR to score a real Python corpus")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	var rels []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != dir && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".py") {
			if info, err := d.Info(); err == nil && info.Size() <= maxFileBytes {
				rel, _ := filepath.Rel(dir, p)
				rels = append(rels, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	cs, rs := pyAccuracy(t, dir, rels)
	report(t, "python corpus "+dir+" ("+strconv.Itoa(len(rels))+" files) vs ast", cs, rs)
}
