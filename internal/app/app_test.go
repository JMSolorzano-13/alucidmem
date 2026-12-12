package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/adapt"
	"github.com/JMSolorzano-13/alucidmem/internal/hygiene"
	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

func newApp(t *testing.T) *App {
	t.Helper()
	st, err := store.Init(t.TempDir(), "t")
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(st, "agent")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func write(t *testing.T, a *App, rel, content string) {
	t.Helper()
	p := filepath.Join(a.St.Root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func save(t *testing.T, a *App, p SaveParams) string {
	t.Helper()
	out, err := a.Save(p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSearchAndPackBudget(t *testing.T) {
	a := newApp(t)
	save(t, a, SaveParams{Type: "guardrail", Topic: "g1", Owner: "architect", Body: "DENY: raw sql\nCHECK: grep -r 'execute(' src"})
	save(t, a, SaveParams{Type: "rule", Topic: "auth/jwt", Owner: "architect", Body: "JWT expiry must be enforced on every protected endpoint"})
	for i := 0; i < 30; i++ {
		save(t, a, SaveParams{Type: "feature", Topic: fmt.Sprintf("feat/%d", i), Owner: "planner", Body: strings.Repeat("payment invoice export words ", 40)})
	}
	if _, _, err := a.St.Handoff(store.HandoffInput{Epic: "e1", Role: "implementer", Task: "jwt", Next: "review", Inv: "gates never skipped"}); err != nil {
		t.Fatal(err)
	}
	out, err := a.Search("jwt expiry", nil, 5)
	if err != nil || !strings.Contains(out, "auth/jwt") {
		t.Fatalf("search failed: %q %v", out, err)
	}
	pk, err := a.Pack("implementer", "e1", "jwt", 400)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pk, "inv: gates never skipped") || !strings.Contains(pk, "g1") || !strings.Contains(pk, "auth/jwt") {
		t.Fatalf("pack missing core items:\n%s", pk)
	}
	if rec.EstimateTokens(pk) > 400+20 {
		t.Fatalf("pack over budget: %d tokens", rec.EstimateTokens(pk))
	}
	if !strings.Contains(pk, "dropped=") {
		t.Fatal("pack must report dropped count")
	}
	if _, err := a.Pack("nobody", "", "", 100); err == nil {
		t.Fatal("unknown role must fail")
	}
}

func TestAnchorDriftThroughVerifyAndGC(t *testing.T) {
	a := newApp(t)
	write(t, a, "svc.py", "def pay(x):\n    return x\n")
	save(t, a, SaveParams{Type: "function_rule", Topic: "pay/rule", Owner: "architect", Anchor: "svc.py#pay", Body: "pay must be idempotent"})
	out, errs, err := a.Verify()
	if err != nil || errs != 0 {
		t.Fatalf("clean verify expected: %q %d %v", out, errs, err)
	}
	write(t, a, "svc.py", "def pay(x, retry=3):\n    return x * 2\n")
	out, _, err = a.Verify()
	if err != nil || !strings.Contains(out, "anchor_drift") {
		t.Fatalf("drift expected: %q %v", out, err)
	}
	dry, err := a.GC(false)
	if err != nil || !strings.Contains(dry, "mark_stale") || !strings.Contains(dry, "DRY-RUN") {
		t.Fatalf("gc dry-run must plan mark_stale: %q", dry)
	}
	r, _ := a.St.Get("pay/rule")
	if r.Status != "active" {
		t.Fatal("dry-run must not change anything")
	}
	if _, err := a.GC(true); err != nil {
		t.Fatal(err)
	}
	r, _ = a.St.Get("pay/rule")
	if r.Status != "stale" {
		t.Fatalf("apply must mark stale, got %s", r.Status)
	}
	pk, _ := a.Pack("implementer", "", "pay idempotent", 500)
	if !strings.Contains(pk, "STALE") {
		t.Fatal("stale record must be flagged in pack")
	}
	if _, err := a.Touch("pay/rule"); err != nil {
		t.Fatal(err)
	}
	r, _ = a.St.Get("pay/rule")
	if r.Status != "active" {
		t.Fatal("touch must reactivate")
	}
	if _, errs, _ := a.Verify(); errs != 0 {
		t.Fatal("verify must be clean after touch")
	}
}

func TestAnchorMustResolveOnSave(t *testing.T) {
	a := newApp(t)
	if _, err := a.Save(SaveParams{Type: "feature", Topic: "x", Owner: "o", Anchor: "nope.py#f", Body: "b"}); err == nil {
		t.Fatal("unresolvable anchor must fail")
	}
}

func TestGCArchivesSupersededLogsAndEpics(t *testing.T) {
	a := newApp(t)
	a.St.Cfg.LogMaxLines = 5
	old, _ := a.St.Save(&rec.Record{Type: "adr", Topic: "d1", Owner: "o", Body: "old"}, store.SaveOpts{})
	save(t, a, SaveParams{Type: "adr", Topic: "d2", Owner: "o", Supersedes: old.ID, Body: "new"})
	var lines []string
	for i := 0; i < 12; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	save(t, a, SaveParams{Type: "log", Topic: "dev", Owner: "o", Body: strings.Join(lines, "\n")})
	if _, _, err := a.St.Handoff(store.HandoffInput{Epic: "done1", Status: "done"}); err != nil {
		t.Fatal(err)
	}
	// age the done epic
	p := a.St.EpicPath("done1")
	data, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(data), "updated: "+rec.Today(), "updated: 2020-01-01", 1)), 0o644)

	dry, err := a.GC(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"archive_record", "compact_log", "archive_epic"} {
		if !strings.Contains(dry, want) {
			t.Fatalf("dry-run missing %s:\n%s", want, dry)
		}
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("dry-run must not move epic")
	}
	if _, err := a.GC(true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("epic must be archived")
	}
	logRec, _ := a.St.Get("dev")
	if n := strings.Count(logRec.Body, "\n") + 1; n != 5 {
		t.Fatalf("log must be compacted to 5 lines, got %d", n)
	}
	if !strings.Contains(logRec.Body, "line 11") || strings.Contains(logRec.Body, "line 0") {
		t.Fatal("log must keep newest lines")
	}
	matches, _ := filepath.Glob(filepath.Join(a.St.Dir, "archive", "*", "*"))
	if len(matches) < 3 {
		t.Fatalf("archive must hold moved files, got %v", matches)
	}
	// nothing was deleted: superseded record still exists in archive
	found := false
	for _, m := range matches {
		if strings.Contains(m, old.ID) {
			found = true
		}
	}
	if !found {
		t.Fatal("superseded record must be archived, not deleted")
	}
}

func TestVerifyFindsStructuralIssues(t *testing.T) {
	a := newApp(t)
	save(t, a, SaveParams{Type: "guardrail", Topic: "g", Owner: "o", Body: "DENY: x"})
	save(t, a, SaveParams{Type: "quality_profile", Topic: "q1", Owner: "o", Body: "x"})
	save(t, a, SaveParams{Type: "quality_profile", Topic: "q2", Owner: "o", Body: "y"})
	save(t, a, SaveParams{Type: "skill", Topic: "s1", Owner: "o", Body: "generate crud endpoints for odoo models with tests"})
	save(t, a, SaveParams{Type: "skill", Topic: "s2", Owner: "o", Body: "generate crud endpoints for odoo models with tests"})
	// duplicate topic via manual file
	r, _ := a.St.Get("g")
	dup := *r
	dup.ID = "guardrail-20261211-zzzzzz"
	dup.Path = filepath.Join(a.St.ContextDir("guardrail"), dup.ID+".md")
	a.St.Write(&dup)
	// stale age
	old, _ := a.St.Get("q1")
	old.LastVerified = "2020-01-01"
	a.St.Write(old)
	out, errs, err := a.Verify()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"guardrail_unverifiable", "single_quality_profile", "skill_near_duplicate", "dup_topic", "stale_age"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in:\n%s", want, out)
		}
	}
	if errs < 2 {
		t.Fatalf("want errors counted, got %d", errs)
	}
}

func TestImportSDD(t *testing.T) {
	a := newApp(t)
	sdd := t.TempDir()
	must := func(rel, c string) {
		p := filepath.Join(sdd, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(c), 0o644)
	}
	must("context_ai.md", "# ctx\nstack: go")
	must("docs/constitution.md", "rule I naming\npassword: Sup3rSecretValue99")
	must("baseline/DEV_LOG.md", strings.Repeat("l\n", 500))
	must("specs/spec-001-x/spec.md", "# spec\nGherkin...")
	must("state.md", "inv: gates never skipped\n\n## Current Cycle\n\ncurrent_role: @implementer\ncurrent_task: \"Task #2\"\nnext_role: @review\nspec_active: spec-001-x\n\n## Context\n\nstatus: IMPLEMENTING\n\n## Notes\n\n- chose argon2\n")
	plan, err := adapt.ImportSDD(a.St, sdd, false)
	if err != nil || len(plan) != 5 {
		t.Fatalf("plan: %v %v", plan, err)
	}
	if all, _ := a.St.List(""); len(all) != 0 {
		t.Fatal("dry-run must not write")
	}
	if _, err := adapt.ImportSDD(a.St, sdd, true); err != nil {
		t.Fatal(err)
	}
	cons, err := a.St.Get("constitution")
	if err != nil || strings.Contains(cons.Body, "Sup3rSecretValue99") {
		t.Fatalf("secret must be redacted on import: %v %v", cons, err)
	}
	dev, _ := a.St.Get("dev_log")
	if n := strings.Count(dev.Body, "\n") + 1; n > a.St.Cfg.LogMaxLines {
		t.Fatalf("log tail not applied: %d", n)
	}
	e, err := a.St.GetEpic("spec-001-x")
	if err != nil || e.Role != "implementer" || e.Next != "review" || e.Inv != "gates never skipped" || len(e.Decisions) != 1 {
		t.Fatalf("epic import wrong: %+v %v", e, err)
	}
	if _, err := os.Stat(filepath.Join(sdd, "state.md")); err != nil {
		t.Fatal("source must stay untouched")
	}
}

func TestImportSDDCanonicalTopicsAndReport(t *testing.T) {
	a := newApp(t)
	root := t.TempDir()
	sdd := filepath.Join(root, ".sdd-skill")
	must := func(rel, c string) {
		p := filepath.Join(sdd, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(c), 0o644)
	}
	must("context_ai.md", "# ctx\nlayers")
	must("baseline/TECH_STACK.md", "go 1.22")
	must("docs/constitution.md", "# C\n## VIII. Naming (ADR-004)\nrule a\n## IX. Tests\nrule b\n")
	must("baseline/ARCHITECTURE_ADR.md", "# A\n## ADR-004 Use sqlite\nbody\n## ADR-005 Use go\nbody\n")
	must("specs/spec-001-x/spec.md", "# spec")
	must("specs/active.json", "{}")
	must("specs/spec-001-x/plan.md", "plan")
	must("specs/bug-002-y/bug.md", "# bug repro")
	must("specs/bug-002-y/tasks.md", "t")
	must("prompts/a.agent", "x")
	must("prompts/b.agent", "x")
	must("human/s.md", "x")
	os.MkdirAll(filepath.Join(root, ".gamedev"), 0o755)

	plan, err := adapt.ImportSDD(a.St, sdd, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"stack/main", "arch/overview", "constitution/viii-naming-adr-004", "constitution/ix-tests", "adr/adr-004", "spec/spec-001-x", "bug/bug-002-y"} {
		if _, err := a.St.Get(topic); err != nil {
			t.Errorf("missing topic %s: %v", topic, err)
		}
	}
	if r, _ := a.St.Get("tech_stack"); r != nil {
		t.Error("legacy topic tech_stack must not be created")
	}
	got := map[string]string{}
	for _, p := range plan {
		if p.Kind == adapt.KindSkipped || p.Kind == adapt.KindHint {
			got[p.Topic] = p.Note
		}
	}
	for _, want := range []string{"prompts/*", "human/*", "specs/*/plan.md", "specs/*/tasks.md", "specs/*", ".gamedev"} {
		if _, ok := got[want]; !ok {
			t.Errorf("plan lacks report line for %s: %v", want, got)
		}
	}
	if !strings.Contains(got["prompts/*"], "2 file") {
		t.Errorf("prompts count: %q", got["prompts/*"])
	}
}

func TestImportSDDKeepsExistingNonSDDRecords(t *testing.T) {
	a := newApp(t)
	save(t, a, SaveParams{Type: "stack", Topic: "stack/main", Owner: "architect", Body: "curated by agent", Source: "inferred"})
	sdd := t.TempDir()
	os.MkdirAll(filepath.Join(sdd, "baseline"), 0o755)
	os.WriteFile(filepath.Join(sdd, "baseline", "TECH_STACK.md"), []byte("from sdd"), 0o644)
	plan, err := adapt.ImportSDD(a.St, sdd, true)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := a.St.Get("stack/main")
	if r == nil || !strings.Contains(r.Body, "curated by agent") {
		t.Fatalf("existing record overwritten: %+v", r)
	}
	kept := false
	for _, p := range plan {
		if p.Kind == adapt.KindSkipped && p.Topic == "stack/main" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("plan must report the kept record: %+v", plan)
	}
	// a record that did come from .sdd-skill is refreshed on re-import
	os.WriteFile(filepath.Join(sdd, "baseline", "TECH_STACK.md"), []byte("v2"), 0o644)
	a2 := newApp(t)
	for i := 0; i < 2; i++ {
		if _, err := adapt.ImportSDD(a2.St, sdd, true); err != nil {
			t.Fatal(err)
		}
	}
	if r, _ := a2.St.Get("stack/main"); r == nil || !strings.Contains(r.Body, "v2") {
		t.Fatalf("sdd-sourced record must stay refreshable: %+v", r)
	}
}

func TestImportSDDReportsTruncation(t *testing.T) {
	a := newApp(t)
	sdd := t.TempDir()
	os.MkdirAll(filepath.Join(sdd, "baseline"), 0o755)
	os.WriteFile(filepath.Join(sdd, "baseline", "DEV_LOG.md"), []byte(strings.Repeat("l\n", 500)), 0o644)
	plan, _ := adapt.ImportSDD(a.St, sdd, false)
	if len(plan) != 1 || !strings.Contains(plan[0].Note, "tail kept") {
		t.Fatalf("truncation must be reported: %+v", plan)
	}
}

func TestExports(t *testing.T) {
	a := newApp(t)
	save(t, a, SaveParams{Type: "adr", Topic: "db", Owner: "o", Body: "use sqlite"})
	j, err := adapt.ExportJSON(a.St)
	if err != nil || !strings.Contains(string(j), `"Topic": "db"`) {
		t.Fatalf("json: %s %v", j, err)
	}
	en, err := adapt.ExportEngram(a.St)
	if err != nil || !strings.Contains(string(en), `"topic_key":"adr/db"`) || !strings.Contains(string(en), `"type":"decision"`) {
		t.Fatalf("engram: %s %v", en, err)
	}
	md, _ := adapt.ExportMarkdown(a.St)
	if !strings.Contains(md, "## adr") {
		t.Fatalf("md: %s", md)
	}
}

func TestHumanFormatIsPlain(t *testing.T) {
	a := newApp(t)
	a.Format = "human"
	if _, _, err := a.St.Handoff(store.HandoffInput{Epic: "e1", Role: "architect", Next: "implement"}); err != nil {
		t.Fatal(err)
	}
	out, err := a.Status()
	if err != nil || !strings.Contains(out, "mermaid") || !strings.Contains(out, "The project is") {
		t.Fatalf("human status: %q %v", out, err)
	}
}

func TestExpiredEpicsFlagged(t *testing.T) {
	a := newApp(t)
	a.St.Handoff(store.HandoffInput{Epic: "old"})
	p := a.St.EpicPath("old")
	data, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(data), "updated: "+rec.Today(), "updated: "+time.Now().AddDate(0, 0, -30).Format(rec.DateLayout), 1)), 0o644)
	issues, err := hygiene.Verify(a.St, a.DB)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, i := range issues {
		if i.Code == "epic_expired" {
			ok = true
		}
	}
	if !ok {
		t.Fatal("expired epic must be reported")
	}
}

func TestSkillCheckVerifyCapAndPackRoles(t *testing.T) {
	a := newApp(t)
	a.St.Cfg.MaxSkills = 2
	save(t, a, SaveParams{Type: "skill", Topic: "sk/ok", Owner: "architect", Body: "add endpoint with tests\nCHECK: go test ./api/..."})
	save(t, a, SaveParams{Type: "skill", Topic: "sk/nocheck", Owner: "architect", Body: "refactor module safely"})
	if _, err := a.Save(SaveParams{Type: "skill", Topic: "sk/third", Owner: "architect", Body: "x\nCHECK: y"}); err == nil {
		t.Fatal("third active skill must be refused at max_skills=2")
	}
	out, errs, err := a.Verify()
	if err != nil || errs == 0 || !strings.Contains(out, "skill_missing_check") {
		t.Fatalf("verify must flag the skill without CHECK as error: %q %v", out, err)
	}
	if strings.Contains(out, "skills_over_cap") {
		t.Fatalf("2 skills at cap 2 is not over cap:\n%s", out)
	}
	a.St.Cfg.MaxSkills = 1
	out, _, _ = a.Verify()
	if !strings.Contains(out, "skills_over_cap") {
		t.Fatalf("missing skills_over_cap:\n%s", out)
	}
	save(t, a, SaveParams{Type: "guardrail", Topic: "g", Owner: "o", Body: "DENY: x\nCHECK: y"})
	for _, role := range []string{"implementer", "review", "tester", "planner"} {
		pk, err := a.Pack(role, "", "", 1500)
		if err != nil || !strings.Contains(pk, "sk/ok") {
			t.Fatalf("%s pack must carry skills: %q %v", role, pk, err)
		}
		if gi, si := strings.Index(pk, "guardrail"), strings.Index(pk, "sk/ok"); gi < 0 || si < gi {
			t.Fatalf("%s: always-on guardrail must come before skills:\n%s", role, pk)
		}
	}
	if pk, _ := a.Pack("sentinel", "", "", 1500); strings.Contains(pk, "sk/ok") {
		t.Fatal("sentinel does not receive skills")
	}
}

func TestEpicSizingInStatusEpicsAndPack(t *testing.T) {
	a := newApp(t)
	if _, err := a.Handoff(store.HandoffInput{Epic: "e1", Role: "planner", Task: "t", Next: "architect",
		Size: "major", Impact: "prod", Lane: "seq", Budget: "tokens=200k rounds=3", FT: "no"}); err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]func() (string, error){
		"epics":  a.Epics,
		"status": a.Status,
		"pack":   func() (string, error) { return a.Pack("planner", "e1", "", 600) },
	} {
		out, err := fn()
		if err != nil || !strings.Contains(out, "size=major impact=prod lane=seq ft=no") || !strings.Contains(out, `budget="tokens=200k rounds=3"`) {
			t.Fatalf("%s lacks sizing: %q %v", name, out, err)
		}
	}
	if _, err := a.Handoff(store.HandoffInput{Epic: "e1", Size: "enormous"}); err == nil {
		t.Fatal("bad enum must be refused")
	}
}

func TestCodeRefsAndCallersEndWithCoverage(t *testing.T) {
	a := newApp(t)
	write(t, a, "svc/a.go", "package svc\n\nfunc Charge(n int) int { return n }\n\nfunc Bill() int { return Charge(2) }\n")
	write(t, a, "svc/b.py", "def run():\n    return Charge(1)\n\ndef Charge(x):\n    return x\n")
	out, err := a.CodeCallers("svc.Charge", 0)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(out, "CALLERS name=Charge n=2 files=2 ambiguity=2") ||
		!strings.Contains(out, "L5 in Bill") || !strings.Contains(out, "L2 in run") {
		t.Fatalf("callers wrong:\n%s", out)
	}
	for _, w := range []string{"COVERAGE files=2", "go=1", "python=1", "go:exact", "python:probable", "absence of results is not proof of absence"} {
		if !strings.HasPrefix(last, "COVERAGE") || !strings.Contains(last, w) {
			t.Fatalf("coverage line must end the output and contain %q:\n%s", w, out)
		}
	}
	refs, err := a.CodeRefs("Charge", 0)
	if err != nil || !strings.HasPrefix(refs, "REFS name=Charge") || !strings.Contains(refs, "call") {
		t.Fatalf("refs: %q %v", refs, err)
	}
	none, _ := a.CodeCallers("NoSuchThing", 0)
	if !strings.Contains(none, "n=0") || !strings.Contains(none, "COVERAGE") {
		t.Fatalf("empty result must still carry coverage:\n%s", none)
	}
}
