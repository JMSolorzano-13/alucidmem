package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

// P4 acceptance: after many simulated specs, memory stays inside its caps and
// no live record is lost.
func TestMemoryStaysBoundedAfterManySpecs(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rec.Now = func() time.Time { return clock }
	t.Cleanup(func() { rec.Now = time.Now })

	a := newApp(t)
	a.St.Cfg.LogMaxLines = 50
	// durable records must survive everything
	save(t, a, SaveParams{Type: "adr", Topic: "adr/core", Owner: "architect", Body: "durable decision"})
	save(t, a, SaveParams{Type: "rule", Topic: "constitution/1", Owner: "architect", Body: "durable rule"})

	const specs = 120 // ~one spec every 3 days => ~360 simulated days
	maxCtx, maxActiveFiles, tokAt70, tokFinal := 0, 0, 0, 0
	for n := 1; n <= specs; n++ {
		clock = clock.AddDate(0, 0, 3)
		epic := fmt.Sprintf("spec-%03d", n)
		if _, _, err := a.St.Handoff(store.HandoffInput{Epic: epic, Role: "implementer", Task: "t", Next: "review"}); err != nil {
			t.Fatalf("spec %d handoff: %v", n, err)
		}
		save(t, a, SaveParams{Type: "feature", Topic: "spec/" + epic, Owner: "planner", Body: strings.Repeat("feature text ", 60)})
		save(t, a, SaveParams{Type: "log", Topic: "dev_log", Owner: "implementer", Body: strings.Repeat(fmt.Sprintf("line spec %d\n", n), 12)})
		if _, _, err := a.St.Handoff(store.HandoffInput{Epic: epic, Status: "done"}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.GC(true); err != nil {
			t.Fatalf("gc at spec %d: %v", n, err)
		}
		all, _ := a.St.List("")
		tok := 0
		for _, r := range all {
			tok += r.Tokens
		}
		if tok > maxCtx {
			maxCtx = tok
		}
		if n == 70 {
			tokAt70 = tok
		}
		tokFinal = tok
		epics, _ := a.St.ListEpics()
		if len(epics) > maxActiveFiles {
			maxActiveFiles = len(epics)
		}
	}
	all, _ := a.St.List("")
	byTopic := map[string]*rec.Record{}
	for _, r := range all {
		byTopic[r.Topic] = r
	}
	for _, topic := range []string{"adr/core", "constitution/1"} {
		if r := byTopic[topic]; r == nil || r.Status != "active" && r.Status != "stale" {
			t.Fatalf("durable record %s lost", topic)
		}
	}
	if byTopic["spec/spec-120"] == nil {
		t.Fatal("newest feature record must still be live")
	}
	if byTopic["spec/spec-001"] != nil {
		t.Fatal("oldest feature record should have been archived after 2x stale window")
	}
	dev := byTopic["dev_log"]
	if n := strings.Count(dev.Body, "\n") + 1; n > 50 {
		t.Fatalf("log not compacted: %d lines", n)
	}
	if maxActiveFiles > 12 {
		t.Fatalf("epic files not archived: peaked at %d", maxActiveFiles)
	}
	// Features age out after 2x stale window (180 days = 60 specs here), so
	// size must plateau: no growth between spec 70 and spec 120.
	if float64(tokFinal) > float64(tokAt70)*1.1 {
		t.Fatalf("context keeps growing: spec70=%d spec120=%d", tokAt70, tokFinal)
	}
	unbounded := specs * 195
	if maxCtx*10 > unbounded*7 {
		t.Fatalf("cleanup saved too little: peak %d vs unbounded ~%d", maxCtx, unbounded)
	}
	t.Logf("specs=%d peak_context_tokens=%d peak_epic_files=%d live_records=%d", specs, maxCtx, maxActiveFiles, len(all))
	if _, errs, err := a.Verify(); err != nil || errs != 0 {
		t.Fatalf("verify must be clean after simulation: errs=%d err=%v", errs, err)
	}
}

func hasGit() bool { _, err := exec.LookPath("git"); return err == nil }

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// P6: two people (branches) add records and epics; merge has no conflicts.
func TestTeamBranchesMergeCleanly(t *testing.T) {
	if !hasGit() {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	st, err := store.Init(root, "team")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(&rec.Record{Type: "rule", Topic: "base", Owner: "o", Body: "base"}, store.SaveOpts{}); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "base")

	work := func(branch, epic string) {
		git(t, root, "checkout", "-q", "-b", branch, "main")
		s, err := store.Find(root)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 5; i++ {
			if _, err := s.Save(&rec.Record{Type: "function_rule", Topic: fmt.Sprintf("%s/rule/%d", branch, i), Owner: "o", Body: "x " + branch}, store.SaveOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := s.Handoff(store.HandoffInput{Epic: epic, Role: "implementer", Task: branch}); err != nil {
			t.Fatal(err)
		}
		git(t, root, "add", "-A")
		git(t, root, "commit", "-qm", branch)
	}
	work("alice", "epic-a")
	work("bob", "epic-b")
	git(t, root, "checkout", "-q", "main")
	git(t, root, "merge", "-q", "--no-edit", "alice")
	git(t, root, "merge", "-q", "--no-edit", "bob") // fails the test on conflict

	s, _ := store.Find(root)
	all, _ := s.List("")
	if len(all) != 11 {
		t.Fatalf("want 11 records after merge, got %d", len(all))
	}
	epics, _ := s.ListEpics()
	if len(epics) != 2 {
		t.Fatalf("want 2 epics, got %d", len(epics))
	}
	// the derived cache must be ignored by git
	a, err := New(s, "agent")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Search("base", nil, 3); err != nil {
		t.Fatal(err)
	}
	if out := git(t, root, "status", "--porcelain"); strings.Contains(out, "index") {
		t.Fatalf("index cache must be gitignored:\n%s", out)
	}
}

// Same-topic edits on two branches are the one known conflict surface.
func TestSameTopicEditConflictsAreVisible(t *testing.T) {
	if !hasGit() {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	git(t, root, "init", "-q", "-b", "main")
	st, _ := store.Init(root, "team")
	r, _ := st.Save(&rec.Record{Type: "rule", Topic: "shared", Owner: "o", Body: "v0"}, store.SaveOpts{})
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "base")
	for _, b := range []string{"a", "b"} {
		git(t, root, "checkout", "-q", "-b", b, "main")
		rr, _ := st.Load(r.Path)
		rr.Body = "edited by " + b
		if err := st.Write(rr); err != nil {
			t.Fatal(err)
		}
		git(t, root, "commit", "-qam", b)
	}
	git(t, root, "checkout", "-q", "a")
	cmd := exec.Command("git", "-C", root, "merge", "--no-edit", "b")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected a visible conflict, got clean merge:\n%s", out)
	}
	git(t, root, "merge", "--abort")
}

// P6 performance with 10,000 records.
func TestPerformance10kRecords(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	a := newApp(t)
	types := []string{"rule", "feature", "function_rule", "adr", "reference"}
	start := time.Now()
	for i := 0; i < 10000; i++ {
		typ := types[i%len(types)]
		r := &rec.Record{ID: fmt.Sprintf("%s-20261211-%06x", strings.ReplaceAll(typ, "_", "-"), i), Type: typ,
			Topic: fmt.Sprintf("t/%d", i), Owner: "o", Status: "active", Scope: "project", Created: "2026-12-11", LastVerified: "2026-12-11",
			Body: fmt.Sprintf("record %d about subsystem%d with payment invoice module %d and keyword%d", i, i%97, i%13, i%1009)}
		if err := os.WriteFile(filepath.Join(a.St.ContextDir(typ), r.ID+".md"), []byte(r.Format()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gen := time.Since(start)
	start = time.Now()
	if _, err := a.Rebuild(); err != nil {
		t.Fatal(err)
	}
	rebuild := time.Since(start)
	start = time.Now()
	changed, _, err := a.DB.Sync()
	noop := time.Since(start)
	if err != nil || changed != 0 {
		t.Fatalf("second sync must be a no-op: %d %v", changed, err)
	}
	start = time.Now()
	out, err := a.Search("keyword7 subsystem3", nil, 10)
	search := time.Since(start)
	if err != nil || !strings.Contains(out, "HITS") {
		t.Fatalf("search: %q %v", out, err)
	}
	start = time.Now()
	pk, err := a.Pack("architect", "", "invoice module keyword5", 1500)
	pack := time.Since(start)
	if err != nil || rec.EstimateTokens(pk) > 1500 {
		t.Fatalf("pack: %d tokens %v", rec.EstimateTokens(pk), err)
	}
	t.Logf("10k records: generate=%v rebuild=%v noop_sync=%v search=%v pack=%v", gen, rebuild, noop, search, pack)
	if rebuild > 30*time.Second || search > time.Second || noop > 3*time.Second || pack > 3*time.Second {
		t.Fatalf("too slow: rebuild=%v noop=%v search=%v pack=%v", rebuild, noop, search, pack)
	}
}
