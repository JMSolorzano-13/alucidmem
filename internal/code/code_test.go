package code

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func find(syms []Symbol, qn string) *Symbol {
	for i := range syms {
		if syms[i].QName == qn {
			return &syms[i]
		}
	}
	return nil
}

func TestExtractGo(t *testing.T) {
	src := "package x\n\n// Doc.\nfunc Add(a, b int) int {\n\treturn a + b\n}\n\ntype S struct{ A int }\n\nfunc (s *S) Run(\n\tx int,\n) error {\n\treturn nil\n}\n\nconst K = 1\n"
	syms, err := Extract("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	add := find(syms, "Add")
	if add == nil || add.Start != 4 || add.End != 6 || add.Conf != "exact" || add.Sig != "func Add(a, b int) int" {
		t.Fatalf("Add wrong: %+v", add)
	}
	if run := find(syms, "S.Run"); run == nil || run.Kind != "method" || run.Start != 10 || run.End != 14 {
		t.Fatalf("S.Run wrong: %+v", run)
	}
	if s := find(syms, "S"); s == nil || s.Kind != "struct" {
		t.Fatalf("S wrong: %+v", s)
	}
	if find(syms, "K") == nil {
		t.Fatal("const K missing")
	}
}

func TestExtractPython(t *testing.T) {
	src := `import os

class Auth(Base):
    """doc"""
    def login(self, user,
              pw):
        x = 1

        return x

    @staticmethod
    async def refresh():
        pass

def helper(x):
    return x
`
	syms, _ := Extract("a.py", []byte(src))
	cls := find(syms, "Auth")
	if cls == nil || cls.Kind != "class" || cls.Start != 3 || cls.End != 13 {
		t.Fatalf("class wrong: %+v", cls)
	}
	login := find(syms, "Auth.login")
	if login == nil || login.Kind != "method" || login.Start != 5 || login.End != 9 || login.Sig != "def login(self, user, pw):" {
		t.Fatalf("login wrong: %+v", login)
	}
	if find(syms, "Auth.refresh") == nil {
		t.Fatal("async method missing")
	}
	h := find(syms, "helper")
	if h == nil || h.Kind != "func" || h.Start != 15 {
		t.Fatalf("helper wrong: %+v", h)
	}
	if h.Conf != "probable" {
		t.Fatal("non-Go must be probable")
	}
}

func TestExtractTS(t *testing.T) {
	src := `export interface User { id: number }

export const fetchUser = async (id: number): Promise<User> => {
  const r = await get("/u/" + id);
  return r;
};

export class Store {
  private items: string[] = [];
  add(x: string) {
    if (x) {
      this.items.push(x);
    }
  }
}

function plain(a) {
  return a;
}
`
	syms, _ := Extract("s.ts", []byte(src))
	for _, qn := range []string{"User", "fetchUser", "Store", "Store.add", "plain"} {
		if find(syms, qn) == nil {
			t.Fatalf("missing %s in %+v", qn, syms)
		}
	}
	if f := find(syms, "fetchUser"); f.End != 6 {
		t.Fatalf("arrow end wrong: %+v", f)
	}
	if find(syms, "Store.if") != nil {
		t.Fatal("keyword must not be a method")
	}
}

func TestExtractRust(t *testing.T) {
	src := "pub struct P { x: i32 }\n\nimpl P {\n    pub fn new() -> Self {\n        P { x: 1 }\n    }\n}\n\nfn main() {}\n"
	syms, _ := Extract("m.rs", []byte(src))
	for _, qn := range []string{"P", "P.new", "main"} {
		if find(syms, qn) == nil {
			t.Fatalf("missing %s in %+v", qn, syms)
		}
	}
}

func TestHashIgnoresTrailingWhitespace(t *testing.T) {
	if HashText("a  \nb\n") != HashText("a\r\nb") {
		t.Fatal("hash must ignore trailing whitespace and CRLF")
	}
	if HashText("a\nb") == HashText("a\nc") {
		t.Fatal("hash must change with content")
	}
}

func TestIndexAnchorsAndDrift(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.py"), []byte("def f():\n    return 1\n"), 0o644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("X=1"), 0o644)
	os.MkdirAll(filepath.Join(root, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(root, "node_modules", "j.js"), []byte("function z(){}"), 0o644)
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`CREATE TABLE codefiles(path TEXT PRIMARY KEY, mtime INTEGER, size INTEGER, sha TEXT, lang TEXT, nsyms INTEGER)`,
		`CREATE TABLE symbols(path TEXT, qname TEXT, kind TEXT, sig TEXT, start INTEGER, end INTEGER, hash TEXT, lang TEXT, conf TEXT, PRIMARY KEY(path, qname, start))`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	cov, err := Index(db, root)
	if err != nil || cov.Parsed != 1 || cov.Symbols != 1 {
		t.Fatalf("index: %+v %v", cov, err)
	}
	h, ok, err := ResolveAnchor(db, "a.py#f")
	if err != nil || !ok {
		t.Fatalf("anchor must resolve: %v %v", ok, err)
	}
	if st, _ := CheckAnchor(db, "a.py#f", h); st != AnchorOK {
		t.Fatalf("want ok got %s", st)
	}
	cov, _ = Index(db, root)
	if cov.Unchanged != 1 || cov.Parsed != 0 {
		t.Fatalf("second run must be incremental: %+v", cov)
	}
	// change body; mtime may be equal within resolution, so change size too
	os.WriteFile(filepath.Join(root, "a.py"), []byte("def f():\n    return 12345\n"), 0o644)
	if _, err := Index(db, root); err != nil {
		t.Fatal(err)
	}
	if st, _ := CheckAnchor(db, "a.py#f", h); st != AnchorDrift {
		t.Fatalf("want drift got %s", st)
	}
	if st, _ := CheckAnchor(db, "a.py#gone", h); st != AnchorMissing {
		t.Fatalf("want missing got %s", st)
	}
	os.Remove(filepath.Join(root, "a.py"))
	cov, _ = Index(db, root)
	if cov.Removed != 1 || cov.Symbols != 0 {
		t.Fatalf("removal not tracked: %+v", cov)
	}
}
