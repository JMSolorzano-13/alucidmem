package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	st, err := Init(t.TempDir(), "t")
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestRecordRoundTrip(t *testing.T) {
	r := &rec.Record{ID: "rule-20261211-abcdef", Type: "rule", Topic: "a/b", Owner: "architect", Status: "active", Scope: "project",
		Created: "2026-12-11", LastVerified: "2026-12-11", Anchor: "x.go#F", AnchorHash: "abc", Body: "line1\nline2"}
	got, err := rec.Parse(r.Format())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != r.ID || got.Topic != r.Topic || got.Body != r.Body || got.Anchor != r.Anchor || got.Tokens == 0 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}

func TestSaveUpsertByTopic(t *testing.T) {
	st := newStore(t)
	a, err := st.Save(&rec.Record{Type: "rule", Topic: "auth", Owner: "architect", Body: "v1"}, SaveOpts{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.Save(&rec.Record{Type: "rule", Topic: "auth", Owner: "architect", Body: "v2"}, SaveOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatalf("same topic must update same record: %s vs %s", a.ID, b.ID)
	}
	all, _ := st.List("rule")
	if len(all) != 1 || all[0].Body != "v2" {
		t.Fatalf("want 1 record with v2, got %d", len(all))
	}
}

func TestSaveRequiresOwnerAndValidType(t *testing.T) {
	st := newStore(t)
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "x", Body: "b"}, SaveOpts{}); err == nil {
		t.Fatal("missing owner must fail")
	}
	if _, err := st.Save(&rec.Record{Type: "nope", Topic: "x", Owner: "o", Body: "b"}, SaveOpts{}); err == nil {
		t.Fatal("bad type must fail")
	}
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "x", Owner: "o", Scope: "weird", Body: "b"}, SaveOpts{}); err == nil {
		t.Fatal("bad scope must fail")
	}
}

func TestSecretsRejectedOrRedacted(t *testing.T) {
	st := newStore(t)
	body := "use password: Sup3rSecretValue99 for db"
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "db", Owner: "o", Body: body}, SaveOpts{}); err == nil {
		t.Fatal("secret must be rejected by default")
	}
	r, err := st.Save(&rec.Record{Type: "rule", Topic: "db", Owner: "o", Body: body}, SaveOpts{Redact: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Body, "Sup3rSecretValue99") || !strings.Contains(r.Body, "REDACTED") {
		t.Fatalf("not redacted: %q", r.Body)
	}
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "p", Owner: "o", Body: "x", Anchor: "config/.env#KEY"}, SaveOpts{}); err == nil {
		t.Fatal("forbidden anchor path must be rejected")
	}
}

func TestSupersedeMarksOld(t *testing.T) {
	st := newStore(t)
	old, _ := st.Save(&rec.Record{Type: "adr", Topic: "db/v1", Owner: "o", Body: "old"}, SaveOpts{})
	if _, err := st.Save(&rec.Record{Type: "adr", Topic: "db/v2", Owner: "o", Body: "new", Supersedes: old.ID}, SaveOpts{}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(old.ID)
	if err != nil || got.Status != "superseded" {
		t.Fatalf("old must be superseded, got %v %v", got, err)
	}
}

func TestGuardrailLimit(t *testing.T) {
	st := newStore(t)
	st.Cfg.MaxGuardrails = 2
	for i := 0; i < 2; i++ {
		if _, err := st.Save(&rec.Record{Type: "guardrail", Topic: fmt.Sprintf("g%d", i), Owner: "o", Body: "DENY: x\nCHECK: y"}, SaveOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Save(&rec.Record{Type: "guardrail", Topic: "g3", Owner: "o", Body: "DENY: x\nCHECK: y"}, SaveOpts{}); err == nil {
		t.Fatal("limit must block third guardrail")
	}
}

func TestEpicHandoffRules(t *testing.T) {
	st := newStore(t)
	st.Cfg.MaxEpics = 2
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Role: "implementer", Task: "t", Inv: "gates never skipped"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Inv: "changed"}); err == nil {
		t.Fatal("invariants must be immutable")
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Inv: "changed", ForceInv: true}); err != nil {
		t.Fatalf("force must override: %v", err)
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e2"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e3"}); err == nil {
		t.Fatal("third active epic must be refused")
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e3"}); err != nil {
		t.Fatalf("slot freed after done: %v", err)
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "Bad Slug"}); err == nil {
		t.Fatal("bad slug must fail")
	}
}

func TestEpicCapPrunesOldestDecisions(t *testing.T) {
	st := newStore(t)
	st.Cfg.ActiveCapTokens = 120
	var decs []string
	for i := 0; i < 9; i++ {
		decs = append(decs, fmt.Sprintf("decision number %d with some extra words to take space", i))
	}
	e, pruned, err := st.Handoff(HandoffInput{Epic: "e1", Task: "t", Decisions: decs})
	if err != nil {
		t.Fatal(err)
	}
	if e.Tokens() > 120 || len(pruned) == 0 {
		t.Fatalf("expected pruning under cap: tokens=%d pruned=%d", e.Tokens(), len(pruned))
	}
	if !strings.Contains(strings.Join(e.Decisions, "|"), "number 8") {
		t.Fatal("newest decision must survive")
	}
}

func TestHandoffRejectsSecretAndForbiddenFile(t *testing.T) {
	st := newStore(t)
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Decisions: []string{"token = abcdefghijklmnop1234"}}); err == nil {
		t.Fatal("secret in decision must fail")
	}
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Files: []string{"deploy/.env"}}); err == nil {
		t.Fatal("forbidden file must fail")
	}
}

func TestConcurrentSavesNoLoss(t *testing.T) {
	st := newStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.Save(&rec.Record{Type: "rule", Topic: fmt.Sprintf("t/%d", i), Owner: "o", Body: "b"}, SaveOpts{})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := st.List("rule")
	if err != nil || len(all) != 40 {
		t.Fatalf("want 40 records, got %d (%v)", len(all), err)
	}
}

func TestSchemaGuard(t *testing.T) {
	st := newStore(t)
	cfg := filepath.Join(st.Dir, "config")
	data, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(data), "schema_version: 1", "schema_version: 99", 1)), 0o644)
	if _, err := Find(st.Root); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("newer schema must be refused, got %v", err)
	}
}

func TestInitIdempotent(t *testing.T) {
	root := t.TempDir()
	if _, err := Init(root, "a"); err != nil {
		t.Fatal(err)
	}
	st, err := Init(root, "b")
	if err != nil || st.Cfg.Project != "a" {
		t.Fatalf("second init must keep config: %v %v", st, err)
	}
}

func TestBodySizeCap(t *testing.T) {
	st := newStore(t)
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "big", Owner: "o", Body: strings.Repeat("a", MaxBodyBytes+1)}, SaveOpts{}); err == nil {
		t.Fatal("oversized body must be refused")
	}
}

func TestEpicSizingFieldsPersistValidateAndCap(t *testing.T) {
	st := newStore(t)
	e, _, err := st.Handoff(HandoffInput{Epic: "e1", Role: "planner", Task: "t", Inv: "gates",
		Size: "major", Impact: "client-large", Lane: "parallel", Budget: "tokens=200k rounds=3", FT: "yes"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetEpic("e1")
	if err != nil || got.Size != "major" || got.Impact != "client-large" || got.Lane != "parallel" || got.Budget != "tokens=200k rounds=3" || got.FT != "yes" {
		t.Fatalf("not persisted: %+v %v", got, err)
	}
	if got.Sizing() != `size=major impact=client-large lane=parallel ft=yes budget="tokens=200k rounds=3"` {
		t.Fatalf("sizing line: %s", got.Sizing())
	}
	if e.Tokens() != got.Tokens() || !strings.Contains(got.Format(), "budget: tokens=200k rounds=3") {
		t.Fatal("sizing fields must count toward the epic token cap")
	}
	// mutable, and unset fields stay
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Size: "normal", Lane: "seq"}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetEpic("e1")
	if got.Size != "normal" || got.Lane != "seq" || got.Impact != "client-large" || got.FT != "yes" {
		t.Fatalf("partial update wrong: %+v", got)
	}
	// invariants rule unchanged
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Inv: "other"}); err == nil {
		t.Fatal("inv must stay immutable")
	}
	for name, in := range map[string]HandoffInput{
		"size":   {Epic: "e1", Size: "huge"},
		"impact": {Epic: "e1", Impact: "client"},
		"lane":   {Epic: "e1", Lane: "fast"},
		"ft":     {Epic: "e1", FT: "maybe"},
		"budget": {Epic: "e1", Budget: strings.Repeat("x", MaxBudgetChars+1)},
		"secret": {Epic: "e1", Budget: "password = hunter2hunter2"},
	} {
		if _, _, err := st.Handoff(in); err == nil {
			t.Fatalf("%s must be refused", name)
		}
	}
	// the 800-token cap still binds with sizing present
	st.Cfg.ActiveCapTokens = 60
	if _, _, err := st.Handoff(HandoffInput{Epic: "e1", Task: strings.Repeat("long task ", 30)}); err == nil {
		t.Fatal("cap must still apply")
	}
	// older epic files without the fields still load
	old := "---\nepic: e9\nstatus: active\nrole: planner\nupdated: 2026-12-11\n---\n## blockers\n## decisions\n## files\n"
	e9, err := parseEpic(old)
	if err != nil || e9.Size != "" || e9.Sizing() != "" {
		t.Fatalf("legacy epic: %+v %v", e9, err)
	}
}

func TestSkillCapAllowsUpdatesOfExistingTopic(t *testing.T) {
	st := newStore(t)
	if st.Cfg.MaxSkills != 12 {
		t.Fatalf("default max_skills must be 12, got %d", st.Cfg.MaxSkills)
	}
	st.Cfg.MaxSkills = 2
	body := func(i int) string { return fmt.Sprintf("skill %d\nCHECK: run test %d", i, i) }
	for i := 0; i < 2; i++ {
		if _, err := st.Save(&rec.Record{Type: "skill", Topic: fmt.Sprintf("s%d", i), Owner: "o", Body: body(i)}, SaveOpts{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.Save(&rec.Record{Type: "skill", Topic: "s2", Owner: "o", Body: body(2)}, SaveOpts{}); err == nil {
		t.Fatal("new active skill over the cap must be refused")
	}
	if _, err := st.Save(&rec.Record{Type: "skill", Topic: "s0", Owner: "o", Body: body(9)}, SaveOpts{}); err != nil {
		t.Fatalf("update of an existing topic must pass: %v", err)
	}
	if err := st.saveConfig(); err != nil {
		t.Fatal(err)
	}
	again, err := open(st.Dir)
	if err != nil || again.Cfg.MaxSkills != 2 || len(again.Cfg.CommentTags) != 3 {
		t.Fatalf("config round trip: %+v %v", again.Cfg, err)
	}
}
