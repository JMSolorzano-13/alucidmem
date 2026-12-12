package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, stdin string, args ...string) (string, int) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(args, strings.NewReader(stdin), &out, &errb)
	return out.String() + errb.String(), code
}

// P5 acceptance: the same project operated from two different "tools"
// (an MCP session and plain CLI calls) keeps state and context.
func TestStateSurvivesAcrossMCPAndCLISessions(t *testing.T) {
	dir := t.TempDir()
	if out, code := run(t, "", "init", "--dir", dir, "--project", "x"); code != 0 {
		t.Fatalf("init: %s", out)
	}
	// "tool A": an MCP client saves context and hands off an epic
	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mem_save","arguments":{"type":"rule","topic":"naming","owner":"architect","body":"files kebab-case"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mem_handoff","arguments":{"epic":"e1","role":"implementer","task":"Task 3","next":"review","decisions":["use httpx"]}}}`,
	}, "\n") + "\n"
	out, code := run(t, reqs, "mcp", "--dir", dir, "--profile", "work")
	if code != 0 || strings.Count(out, `"isError":false`) != 2 {
		t.Fatalf("mcp session failed (%d): %s", code, out)
	}
	// "tool B": a fresh CLI process reads the same state
	pk, code := run(t, "", "pack", "--dir", dir, "--role", "implementer", "--epic", "e1", "--query", "naming")
	if code != 0 || !strings.Contains(pk, "Task 3") || !strings.Contains(pk, "use httpx") || !strings.Contains(pk, "kebab-case") {
		t.Fatalf("state lost across tools:\n%s", pk)
	}
	// and the other direction: CLI writes, a new MCP session reads
	if _, code := run(t, "decision body from stdin", "save", "--dir", dir, "--type", "adr", "--topic", "db", "--owner", "architect"); code != 0 {
		t.Fatal("save from stdin failed")
	}
	out, _ = run(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"mem_get","arguments":{"key":"db"}}}`+"\n", "mcp", "--dir", dir, "--profile", "read")
	if !strings.Contains(out, "decision body from stdin") {
		t.Fatalf("cli write not visible to mcp: %s", out)
	}
}

func TestFlagsAfterPositionals(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--dir", dir)
	sdd := filepath.Join(t.TempDir(), ".sdd-skill")
	os.MkdirAll(sdd, 0o755)
	os.WriteFile(filepath.Join(sdd, "context_ai.md"), []byte("ctx"), 0o644)
	out, code := run(t, "", "import", "sdd", sdd, "--apply", "--dir", dir)
	if code != 0 || !strings.Contains(out, "IMPORTED") {
		t.Fatalf("flags after positionals must work: %s", out)
	}
}

func TestSetupApplyMergesWithBackup(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".mcp.json")
	os.WriteFile(cfg, []byte(`{"mcpServers":{"other":{"command":"x"}},"keep":1}`), 0o644)
	out, code := run(t, "", "setup", "claude-code", "--dir", dir, "--apply")
	if code != 0 || !strings.Contains(out, "backup:") {
		t.Fatalf("setup: %s", out)
	}
	var doc map[string]any
	data, _ := os.ReadFile(cfg)
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	servers := doc["mcpServers"].(map[string]any)
	if servers["other"] == nil || servers["alucidmem"] == nil || doc["keep"] == nil {
		t.Fatalf("merge lost keys: %s", data)
	}
	baks, _ := filepath.Glob(cfg + ".bak-*")
	if len(baks) != 1 {
		t.Fatal("backup missing")
	}
	// dry-run default must not write
	dir2 := t.TempDir()
	if _, code := run(t, "", "setup", "cursor", "--dir", dir2); code != 0 {
		t.Fatal("dry-run failed")
	}
	if _, err := os.Stat(filepath.Join(dir2, ".cursor", "mcp.json")); err == nil {
		t.Fatal("dry-run wrote a file")
	}
	// broken JSON must not be overwritten
	os.WriteFile(cfg, []byte("{not json"), 0o644)
	if _, code := run(t, "", "setup", "claude-code", "--dir", dir, "--apply"); code == 0 {
		t.Fatal("invalid JSON must abort")
	}
	if b, _ := os.ReadFile(cfg); string(b) != "{not json" {
		t.Fatal("invalid file was modified")
	}
}

func TestPurgeNeedsExplicitConsent(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--dir", dir)
	if _, code := run(t, "", "purge-archive", "--dir", dir, "--apply"); code == 0 {
		t.Fatal("purge --apply without --yes must be refused")
	}
}

func TestVerifyExitCode(t *testing.T) {
	dir := t.TempDir()
	run(t, "", "init", "--dir", dir)
	run(t, "", "save", "--dir", dir, "--type", "quality_profile", "--topic", "a", "--owner", "o", "--body", "x")
	run(t, "", "save", "--dir", dir, "--type", "quality_profile", "--topic", "b", "--owner", "o", "--body", "y")
	if _, code := run(t, "", "verify", "--dir", dir); code != 1 {
		t.Fatalf("verify errors must exit 1, got %d", code)
	}
}

func TestEvalScoring(t *testing.T) {
	task := evalTask{MustInclude: []string{"alpha", "beta"}, MustNotInclude: []string{"STALE"}, MaxTokens: 100}
	if s, _, _ := score(task, "Alpha and a stale word", 50); s != 10-3.5 {
		t.Fatalf("score=%v", s)
	}
	if s, _, _ := score(task, "alpha beta [x STALE]", 150); s != 7 {
		t.Fatalf("score=%v", s)
	}
}

func TestV02CommandsEndToEnd(t *testing.T) {
	dir := t.TempDir()
	if out, code := run(t, "", "version"); code != 0 || !strings.Contains(out, "0.2.0") {
		t.Fatalf("version: %q", out)
	}
	run(t, "", "init", "--dir", dir)
	os.WriteFile(filepath.Join(dir, "m.go"), []byte("package m\n\n// @sdd-note: keep\nfunc A() { B() }\n\nfunc B() {}\n"), 0o644)
	out, code := run(t, "", "code", "callers", "B", "--dir", dir)
	if code != 0 || !strings.Contains(out, "L4 in A") || !strings.Contains(out, "COVERAGE files=1") {
		t.Fatalf("callers: %s", out)
	}
	if out, _ = run(t, "", "code", "refs", "B", "--dir", dir); !strings.Contains(out, "REFS name=B n=1") {
		t.Fatalf("refs: %s", out)
	}
	if out, _ = run(t, "", "code", "comments", "--dir", dir); !strings.Contains(out, "lines=1") || !strings.Contains(out, "L3") {
		t.Fatalf("comments: %s", out)
	}
	if out, _ = run(t, "", "code", "comments", "--tag", "@nothing-", "--dir", dir); !strings.Contains(out, "lines=0") {
		t.Fatalf("--tag override: %s", out)
	}
	out, code = run(t, "", "handoff", "--dir", dir, "--epic", "e1", "--role", "planner", "--size", "major", "--impact", "mvp",
		"--lane", "seq", "--budget", "tokens=200k rounds=3", "--ft", "yes")
	if code != 0 {
		t.Fatalf("handoff: %s", out)
	}
	if out, _ = run(t, "", "epics", "--dir", dir); !strings.Contains(out, "size=major impact=mvp lane=seq ft=yes") {
		t.Fatalf("epics: %s", out)
	}
	if _, code = run(t, "", "handoff", "--dir", dir, "--epic", "e1", "--size", "giant"); code == 0 {
		t.Fatal("invalid size must fail")
	}
	if out, _ = run(t, "", "setup", "instructions"); !strings.Contains(out, "code_callers") {
		t.Fatalf("instructions: %s", out)
	}
}
