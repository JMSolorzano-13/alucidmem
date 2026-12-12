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
