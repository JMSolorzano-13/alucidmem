// Package hygiene finds stale, drifted or oversized memory and applies safe
// cleanup. Nothing is ever deleted by gc: it archives, and dry-run is default.
package hygiene

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/JMSolorzano-13/alucidmem/internal/code"
	"github.com/JMSolorzano-13/alucidmem/internal/index"
	"github.com/JMSolorzano-13/alucidmem/internal/rec"
	"github.com/JMSolorzano-13/alucidmem/internal/redact"
	"github.com/JMSolorzano-13/alucidmem/internal/store"
)

var checkLineRe = regexp.MustCompile(`(?m)^CHECK:\s*\S`)

// Issue is one verify finding.
type Issue struct {
	Severity string // error | warn
	Code     string
	Target   string
	Msg      string
}

// Verify checks the whole memory without changing anything.
func Verify(st *store.Store, db *index.DB) ([]Issue, error) {
	var out []Issue
	add := func(sev, code, target, msg string) { out = append(out, Issue{sev, code, target, msg}) }
	all, err := st.List("")
	if err != nil {
		return nil, err
	}
	byID := map[string]*rec.Record{}
	for _, r := range all {
		byID[r.ID] = r
	}
	live := map[string][]*rec.Record{}
	total := 0
	staleCut := rec.Now().Add(-time.Duration(st.Cfg.StaleDays) * 24 * time.Hour)
	for _, r := range all {
		if r.Status == "superseded" || r.Status == "archived" {
			continue
		}
		total += r.Tokens
		key := r.Type + "|" + r.Topic + "|" + r.Scope
		live[key] = append(live[key], r)
		if err := r.Validate(); err != nil {
			add("error", "invalid", r.ID, err.Error())
		}
		if f := redact.Scan(r.Body); len(f) > 0 {
			add("error", "secret", r.ID, fmt.Sprintf("secret pattern %s at body line %d", f[0].Name, f[0].Line))
		}
		if t, err := time.Parse(rec.DateLayout, r.LastVerified); err == nil && t.Before(staleCut) && r.Type != "log" && r.Status == "active" {
			add("warn", "stale_age", r.ID, fmt.Sprintf("last_verified %s older than %dd", r.LastVerified, st.Cfg.StaleDays))
		}
		if r.Anchor != "" {
			state, err := code.CheckAnchor(db.SQL, r.Anchor, r.AnchorHash)
			if err != nil {
				return nil, err
			}
			switch state {
			case code.AnchorMissing:
				add("error", "anchor_missing", r.ID, "anchor "+r.Anchor+" not found in code index")
			case code.AnchorDrift:
				add("warn", "anchor_drift", r.ID, "code under "+r.Anchor+" changed since last verification")
			}
		}
		if r.Supersedes != "" {
			if _, ok := byID[r.Supersedes]; !ok {
				add("warn", "supersedes_missing", r.ID, "supersedes unknown id "+r.Supersedes)
			}
		}
		if r.Type == "guardrail" && !checkLineRe.MatchString(r.Body) {
			add("warn", "guardrail_unverifiable", r.ID, "no CHECK: line (a guardrail must be checkable)")
		}
		if r.Type == "skill" && !checkLineRe.MatchString(r.Body) {
			add("error", "skill_missing_check", r.ID, "no CHECK: line (a skill must state how to verify its result)")
		}
		if r.Type == "log" {
			if n := strings.Count(r.Body, "\n") + 1; n > st.Cfg.LogMaxLines {
				add("warn", "log_oversized", r.ID, fmt.Sprintf("%d lines > log_max_lines=%d", n, st.Cfg.LogMaxLines))
			}
		}
	}
	for key, rs := range live {
		if len(rs) > 1 {
			ids := make([]string, len(rs))
			for i, r := range rs {
				ids[i] = r.ID
			}
			add("error", "dup_topic", key, "multiple live records: "+strings.Join(ids, ","))
		}
	}
	for _, typ := range []string{"quality_profile"} {
		n := 0
		for _, r := range all {
			if r.Type == typ && r.Status == "active" {
				n++
			}
		}
		if n > 1 {
			add("error", "single_"+typ, typ, fmt.Sprintf("%d active, expected at most 1", n))
		}
	}
	g := 0
	for _, r := range all {
		if r.Type == "guardrail" && r.Status == "active" {
			g++
		}
	}
	if g > st.Cfg.MaxGuardrails {
		add("error", "guardrail_limit", "guardrail", fmt.Sprintf("%d active > max_guardrails=%d", g, st.Cfg.MaxGuardrails))
	}
	nSkills := 0
	for _, r := range all {
		if r.Type == "skill" && r.Status == "active" {
			nSkills++
		}
	}
	if nSkills > st.Cfg.MaxSkills {
		add("warn", "skills_over_cap", "skill", fmt.Sprintf("%d active > max_skills=%d", nSkills, st.Cfg.MaxSkills))
	}
	add2 := nearDuplicateSkills(all)
	for _, s := range add2 {
		add("warn", "skill_near_duplicate", s[0], "similar to "+s[1])
	}
	if total > st.Cfg.ContextCapTokens {
		add("warn", "context_oversized", "context", fmt.Sprintf("%d tokens > context_cap_tokens=%d", total, st.Cfg.ContextCapTokens))
	}
	epics, err := st.ListEpics()
	if err != nil {
		return nil, err
	}
	activeN := 0
	for _, e := range epics {
		if e.Status == "active" {
			activeN++
		}
	}
	if activeN > st.Cfg.MaxEpics {
		add("error", "epic_limit", "active", fmt.Sprintf("%d active epics > max_epics=%d", activeN, st.Cfg.MaxEpics))
	}
	expired, err := st.ExpiredEpics()
	if err != nil {
		return nil, err
	}
	for _, e := range expired {
		add("warn", "epic_expired", e.Epic, fmt.Sprintf("not updated since %s (ttl %dd)", e.Updated, st.Cfg.ActiveTTLDays))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity == "error"
		}
		return out[i].Code+out[i].Target < out[j].Code+out[j].Target
	})
	return out, nil
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}]{3,}`)

func tokens(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range wordRe.FindAllString(strings.ToLower(s), -1) {
		m[w] = true
	}
	return m
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func nearDuplicateSkills(all []*rec.Record) [][2]string {
	var skills []*rec.Record
	for _, r := range all {
		if r.Type == "skill" && r.Status == "active" {
			skills = append(skills, r)
		}
	}
	var out [][2]string
	for i := 0; i < len(skills); i++ {
		for j := i + 1; j < len(skills); j++ {
			if jaccard(tokens(skills[i].Topic+" "+skills[i].Body), tokens(skills[j].Topic+" "+skills[j].Body)) >= 0.8 {
				out = append(out, [2]string{skills[i].ID, skills[j].ID})
			}
		}
	}
	return out
}

// archivable lists types that gc may archive once stale for twice the stale
// window. Durable types (adr, rule, architecture, stack, guardrail,
// quality_profile, glossary, skill) are only flagged, never auto-archived.
var archivable = map[string]bool{"feature": true, "reference": true, "log": true, "function_rule": true}

// Action is one planned or applied cleanup step.
type Action struct {
	Kind   string
	Target string
	Detail string
}

// GC plans cleanup and, when apply is true, performs it. Never deletes.
func GC(st *store.Store, db *index.DB, apply bool) ([]Action, error) {
	var acts []Action
	all, err := st.List("")
	if err != nil {
		return nil, err
	}
	staleCut := rec.Now().Add(-time.Duration(st.Cfg.StaleDays) * 24 * time.Hour)
	for _, r := range all {
		switch {
		case r.Status == "superseded" || r.Status == "archived":
			acts = append(acts, Action{"archive_record", r.ID, "status=" + r.Status})
			if apply {
				if _, err := st.Archive(r.Path); err != nil {
					return nil, err
				}
			}
			continue
		case r.Type == "log":
			lines := strings.Split(r.Body, "\n")
			if len(lines) > st.Cfg.LogMaxLines {
				cut := len(lines) - st.Cfg.LogMaxLines
				acts = append(acts, Action{"compact_log", r.ID, fmt.Sprintf("move %d oldest lines to archive, keep %d", cut, st.Cfg.LogMaxLines)})
				if apply {
					if err := archiveLogHead(st, r, lines[:cut]); err != nil {
						return nil, err
					}
					r.Body = strings.Join(lines[cut:], "\n")
					if err := st.Write(r); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		if r.Status == "stale" && archivable[r.Type] {
			if t, err := time.Parse(rec.DateLayout, r.LastVerified); err == nil && t.Before(rec.Now().Add(-2*time.Duration(st.Cfg.StaleDays)*24*time.Hour)) {
				acts = append(acts, Action{"archive_record", r.ID, fmt.Sprintf("stale and unverified for over %dd", 2*st.Cfg.StaleDays)})
				if apply {
					if _, err := st.Archive(r.Path); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		if r.Status != "active" {
			continue
		}
		reason := ""
		if t, err := time.Parse(rec.DateLayout, r.LastVerified); err == nil && t.Before(staleCut) {
			reason = "older than " + fmt.Sprint(st.Cfg.StaleDays) + "d"
		}
		if r.Anchor != "" {
			state, err := code.CheckAnchor(db.SQL, r.Anchor, r.AnchorHash)
			if err != nil {
				return nil, err
			}
			if state != code.AnchorOK {
				reason = "anchor " + string(state)
			}
		}
		if reason != "" {
			acts = append(acts, Action{"mark_stale", r.ID, reason})
			if apply {
				r.Status = "stale"
				if err := st.Write(r); err != nil {
					return nil, err
				}
			}
		}
	}
	epics, err := st.ListEpics()
	if err != nil {
		return nil, err
	}
	doneCut := rec.Now().Add(-7 * 24 * time.Hour)
	expired, err := st.ExpiredEpics()
	if err != nil {
		return nil, err
	}
	exp := map[string]bool{}
	for _, e := range expired {
		exp[e.Epic] = true
	}
	for _, e := range epics {
		t, perr := time.Parse(rec.DateLayout, e.Updated)
		old := perr != nil || t.Before(doneCut)
		if (e.Status == "done" || e.Status == "archived") && old || exp[e.Epic] {
			why := "status=" + e.Status + " updated=" + e.Updated
			if exp[e.Epic] {
				why = "expired (ttl " + fmt.Sprint(st.Cfg.ActiveTTLDays) + "d) updated=" + e.Updated
			}
			acts = append(acts, Action{"archive_epic", e.Epic, why})
			if apply {
				if _, err := st.Archive(st.EpicPath(e.Epic)); err != nil {
					return nil, err
				}
			}
		}
	}
	return acts, nil
}

func archiveLogHead(st *store.Store, r *rec.Record, head []string) error {
	dir := filepath.Join(st.Dir, "archive", rec.Today())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("hygiene: mkdir archive: %w", err)
	}
	name := filepath.Join(dir, fmt.Sprintf("log__%s__head-%d.txt", r.ID, time.Now().UnixNano()))
	return store.AtomicWrite(name, []byte(strings.Join(head, "\n")+"\n"))
}

// PurgeArchive permanently deletes archive day-folders older than days.
// It only deletes when apply is true; the CLI also requires explicit consent.
func PurgeArchive(st *store.Store, days int, apply bool) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(st.Dir, "archive"))
	if err != nil {
		return nil, fmt.Errorf("hygiene: read archive: %w", err)
	}
	cut := rec.Now().Add(-time.Duration(days) * 24 * time.Hour)
	var gone []string
	for _, e := range entries {
		t, err := time.Parse(rec.DateLayout, e.Name())
		if err != nil || !e.IsDir() || !t.Before(cut) {
			continue
		}
		gone = append(gone, e.Name())
		if apply {
			if err := os.RemoveAll(filepath.Join(st.Dir, "archive", e.Name())); err != nil {
				return nil, fmt.Errorf("hygiene: purge %s: %w", e.Name(), err)
			}
		}
	}
	return gone, nil
}
