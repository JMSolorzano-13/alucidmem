package code

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func refSet(refs []Ref) map[string]bool {
	m := map[string]bool{}
	for _, r := range refs {
		m[r.Kind+":"+r.Name+"@"+strconv.Itoa(r.Line)] = true
	}
	return m
}

func extractRefsOf(t *testing.T, path, src string) []Ref {
	t.Helper()
	syms, err := Extract(path, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	refs, err := ExtractRefs(path, []byte(src), syms)
	if err != nil {
		t.Fatal(err)
	}
	return refs
}

func want(t *testing.T, refs []Ref, in ...string) {
	t.Helper()
	got := refSet(refs)
	for _, k := range in {
		neg := strings.HasPrefix(k, "!")
		k = strings.TrimPrefix(k, "!")
		if got[k] == neg {
			t.Errorf("ref %q: present=%v, want present=%v\nall: %v", k, got[k], !neg, got)
		}
	}
}

func TestRefsGoExact(t *testing.T) {
	src := `package x

import str "strings"

func Add(a, b int) int { return a + b }

type S struct{ cnt int }

func (st *S) Run() int {
	v := Add(st.cnt, 2)
	return str.Count("a", "b") + helper(v) + len("x")
}

func helper(q int) int { return Add(q, q) }
`
	refs := extractRefsOf(t, "x.go", src)
	want(t, refs,
		"call:Add@10", "call:Count@11", "call:helper@11", "call:Add@14",
		"ref:cnt@10", "ref:st@10", "ref:str@11", // selector field, receiver use, import alias use
		"!call:Add@5", "!ref:Add@5", "!ref:Run@9", "!ref:S@7", "!ref:str@3", // definitions are not references
	)
	for _, r := range refs {
		if r.Name == "Add" && r.Line == 10 && r.Enclosing != "S.Run" {
			t.Fatalf("enclosing wrong: %+v", r)
		}
		if r.Name == "Add" && r.Line == 14 && r.Enclosing != "helper" {
			t.Fatalf("enclosing wrong: %+v", r)
		}
	}
}

func TestRefsPythonSkipsCommentsStringsAndDefs(t *testing.T) {
	src := `import os
# helper(1) in a comment

def helper(x):
    """docstring calls helper(2)"""
    return x

class A:
    def go(self):
        s = "helper(3)"
        t = f"{helper(4)} and {self.go()}"
        return helper(5) + len(s) + os.getpid() + helper (6)
`
	refs := extractRefsOf(t, "a.py", src)
	want(t, refs,
		"call:helper@11", "call:go@11", "call:helper@12", "call:len@12", "call:getpid@12",
		"!call:helper@2", "!call:helper@5", "!call:helper@10", "!call:helper@4", "!call:go@9", "!ref:helper@4",
		"!ref:self@11",
	)
	for _, r := range refs {
		if r.Name == "helper" && r.Line == 12 && r.Enclosing != "A.go" {
			t.Fatalf("enclosing wrong: %+v", r)
		}
	}
}

func TestRefsTSAndJS(t *testing.T) {
	src := "export class Store {\n  add(x: string) {\n    this.items.push(fmt(x));\n  }\n}\n" +
		"const msg = `total ${compute(1)} ok`;\n" +
		"// compute(9) in a comment\n" +
		"const re = /compute\\(2\\)/g;\n" +
		"const q = a / b; run(q);\n" +
		"/* run(3) */\n"
	refs := extractRefsOf(t, "s.ts", src)
	want(t, refs, "call:push@3", "call:fmt@3", "call:compute@6", "call:run@9",
		"!call:compute@7", "!call:compute@8", "!call:run@10", "!call:add@2")
	for _, r := range refs {
		if r.Name == "fmt" && r.Enclosing != "Store.add" {
			t.Fatalf("enclosing wrong: %+v", r)
		}
	}
}

func TestRefsRust(t *testing.T) {
	src := "pub struct P { x: i32 }\n\nimpl P {\n    pub fn new() -> Self {\n        println!(\"make()\");\n        let c = 'a';\n        let r: &'static str = r#\"call()\"#;\n        Self::build(c)\n    }\n}\n\nfn build(c: char) {}\n"
	refs := extractRefsOf(t, "m.rs", src)
	want(t, refs, "call:println@5", "call:build@8", "!call:make@5", "!call:call@7", "!call:new@4", "!ref:static@7")
}

func TestRefsGDScript(t *testing.T) {
	src := "extends Node\n\nfunc _ready():\n\tvar n = $Sprite\n\tprint(\"spawn(1)\")\n\tspawn(n)\n\nfunc spawn(x):\n\tpass\n"
	refs := extractRefsOf(t, "p.gd", src)
	want(t, refs, "call:print@5", "call:spawn@6", "!call:spawn@5", "!call:spawn@8", "!ref:Sprite@4")
}

func TestRefsQueryAmbiguityAndIncremental(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.py", "class A:\n    def run(self):\n        return 1\n\nclass B:\n    def run(self):\n        return A().run()\n")
	write("b.py", "from a import A\n\ndef main():\n    return A().run()\n")
	db := newTestDB(t)
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	r, err := Refs(db, "A.run", true, 50)
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "run" || r.Total != 2 || r.Files != 2 || r.Ambiguity != 2 || len(r.Defs) != 2 {
		t.Fatalf("callers: %+v", r)
	}
	if r.Refs[0].Path != "a.py" || r.Refs[0].Enclosing != "B.run" || r.Refs[1].Enclosing != "main" {
		t.Fatalf("enclosing/order wrong: %+v", r.Refs)
	}
	all, _ := Refs(db, "main", false, 50)
	if all.Total != 0 || all.Ambiguity != 1 {
		t.Fatalf("main has a definition and no references: %+v", all)
	}

	// Incremental: only the changed file is re-parsed; its old refs are replaced.
	write("b.py", "from a import A\n\ndef main():\n    return 7\n")
	cov, err := Index(db, root)
	if err != nil || cov.Parsed != 1 || cov.Unchanged != 1 {
		t.Fatalf("incremental: %+v %v", cov, err)
	}
	r, _ = Refs(db, "run", true, 50)
	if r.Total != 1 {
		t.Fatalf("stale refs of changed file must be gone: %+v", r)
	}
	os.Remove(filepath.Join(root, "a.py"))
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	if r, _ = Refs(db, "run", false, 50); r.Total != 0 {
		t.Fatalf("refs of removed file must be gone: %+v", r)
	}
}

func TestRefsLayerUpgradeReparsesOnce(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.py"), []byte("def f():\n    return g()\n"), 0o644)
	db := newTestDB(t)
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM refs; DELETE FROM meta WHERE k='code_layer'`); err != nil {
		t.Fatal(err)
	}
	cov, _ := Index(db, root)
	if cov.Parsed != 1 || cov.Refs == 0 {
		t.Fatalf("a database from an older layer must be re-parsed once: %+v", cov)
	}
	if cov, _ = Index(db, root); cov.Parsed != 0 {
		t.Fatalf("second run must be incremental: %+v", cov)
	}
}

func TestCommentsTags(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n// @sdd-spec: S1\nvar x = \"@sdd-not a comment\"\nfunc f() {} // @human-debug trace\n"), 0o644)
	os.WriteFile(filepath.Join(root, "b.py"), []byte("# @asdd-note keep\nx = 1\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(root, "node_modules", "z.js"), []byte("// @sdd-x\n"), 0o644)
	rep, err := Comments(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Scanned != 2 || rep.Lines != 3 || len(rep.Files) != 2 || rep.Tokens == 0 {
		t.Fatalf("report: %+v", rep)
	}
	one, err := Comments(root, []string{"a.go"}, []string{"@sdd-"})
	if err != nil || one.Lines != 1 || one.Files[0].Lines[0].Line != 2 {
		t.Fatalf("path+tag filter: %+v %v", one, err)
	}
	if _, err := Comments(root, []string{"../x"}, nil); err == nil {
		t.Fatal("paths outside the project must be refused")
	}
}

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE codefiles(path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER, sha TEXT, lang TEXT, nsyms INTEGER)`,
		`CREATE TABLE symbols(path TEXT, qname TEXT, kind TEXT, sig TEXT, start INTEGER, end INTEGER, hash TEXT, lang TEXT, conf TEXT, PRIMARY KEY(path, qname, start))`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestRefsNameMatchIsCaseSensitive(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.py"), []byte("class P:\n    def Name(self):\n        return 1\n\ndef name():\n    return Name()\n"), 0o644)
	db := newTestDB(t)
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	r, err := Refs(db, "P.name", false, 10)
	if err != nil || r.Ambiguity != 1 || r.Defs[0].QName != "name" {
		t.Fatalf("only the lower-case definition matches: %+v %v", r, err)
	}
}
